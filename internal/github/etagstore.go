package github

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"
)

// The conditional-request cache in the database (#3162).
//
// The client keeps the ETags and answers of its reads in memory (limit.go:
// cachedFor, keep), so a read of something unchanged is asked with
// If-None-Match and GitHub's 304, which it doesn't count against the
// limit, is answered from memory. A new server copy starts with that
// memory empty. With an AnswerStore (the database), StoredAnswers keeps a
// second level: on a memory miss the client reads the stored answer (and
// puts it in memory), and the answers it keeps are written behind,
// batched about every 10 seconds and when the copy stops, never on the
// request path. So a new copy starts warm, and copies share what they
// read.
//
// What is stored is exactly what the memory cache keeps: a GET answer with
// an ETag, its body (at most maxCachedBody), keyed by the API address, the
// installation (limit.go's key: the repository owner's installation, the
// App's own calls, or the plain token) and the request path with its
// query. Never a request header: no token is stored. An answer kept for
// one installation is never used for another's request. The store holds
// at most maxCached answers and maxCacheBytes of bodies, the least
// recently used dropped first, and deletes those unused for
// StoredAnswerUnused.
//
// The database is a cache here: when it can't be read or written, calls go
// on as without it (asked without If-None-Match), reads of it pause for
// answerDownWait, and a warning is logged at most once a minute.

// Bounds of the stored answers, the same as the memory cache's.
const (
	// StoredAnswersMax is the most answers stored.
	StoredAnswersMax = maxCached
	// StoredAnswersBytes is the most bytes of bodies stored.
	StoredAnswersBytes = maxCacheBytes
	// StoredAnswerUnused is how long an answer nobody used is kept.
	StoredAnswerUnused = 24 * time.Hour
)

// Defaults of StoredAnswers.
const (
	// answerSaveEvery is about how often kept answers are written; each
	// wait is spread by up to a quarter either way.
	answerSaveEvery = 10 * time.Second
	// answerReadWait caps a read of the store on the request path.
	answerReadWait = 500 * time.Millisecond
	// answerDownWait is how long the store isn't read after it failed, so
	// a database that is down doesn't slow every call.
	answerDownWait = 10 * time.Second
	// answerWarnEvery is the least time between two warnings about the
	// store.
	answerWarnEvery = time.Minute
)

// StoredAnswer is one answer in an AnswerStore.
type StoredAnswer struct {
	// API is the client's API address (BaseURL, in lower case).
	API string
	// Installation is the client's key for the installation the request
	// was made with ("installation:<owner>", "app" or "token").
	Installation string
	// Path is the request path with its query.
	Path string
	// ETag and Body are GitHub's answer: empty for a use only (SaveAnswers'
	// used list).
	ETag string
	Body []byte
	// Saved is when the answer came; Used when it was last used.
	Saved, Used time.Time
}

// AnswerStore keeps the answers for every server copy (store.DB, through
// cmd/mergepace).
type AnswerStore interface {
	// StoredAnswer returns the answer stored for api, installation and
	// path; ok is false when there is none.
	StoredAnswer(ctx context.Context, api, installation, path string) (etag string, body []byte, ok bool, err error)
	// SaveAnswers writes put (replacing an older answer for the same key,
	// never a newer one), notes the uses in used (ETag and Body empty),
	// and deletes the answers unused since now minus StoredAnswerUnused
	// and those over StoredAnswersMax or StoredAnswersBytes, least
	// recently used first.
	SaveAnswers(ctx context.Context, put, used []StoredAnswer, now time.Time) error
}

// pendingAnswer is an answer or a use waiting to be written.
type pendingAnswer struct {
	installation, path string
	etag               string // empty: a use only
	body               []byte
	saved, used        time.Time
}

// StoredAnswers keeps a client's conditional-request cache in an
// AnswerStore. Make it with Client.KeepAnswers, run Run until the server
// stops, then call Stop.
type StoredAnswers struct {
	client *Client
	store  AnswerStore
	api    string
	// Every is about how often answers are written; answerSaveEvery when
	// zero.
	Every     time.Duration
	saveClock // After and Spread, for tests

	save sync.Mutex // one write at a time

	mu        sync.Mutex
	pending   map[string]*pendingAnswer // by installation + "\n" + path
	pbytes    int
	downUntil time.Time // the store isn't read until then
	warned    time.Time // the last warning
}

// KeepAnswers keeps the client's conditional-request cache in store too,
// from now on: read on a memory miss, written behind by Run. Call it once,
// before the client is used.
func (c *Client) KeepAnswers(store AnswerStore) *StoredAnswers {
	s := &StoredAnswers{client: c, store: store, api: strings.ToLower(strings.TrimRight(c.BaseURL, "/")), pending: map[string]*pendingAnswer{}}
	c.st.mu.Lock()
	c.st.answers = s
	c.st.mu.Unlock()
	return s
}

// load reads the stored answer for path under the installation key, or
// returns an empty etag: none stored, one that isn't usable, or the store
// failed or is resting after a failure.
func (s *StoredAnswers) load(ctx context.Context, key, path string) (etag string, body []byte) {
	now := s.client.now()
	s.mu.Lock()
	down := now.Before(s.downUntil)
	s.mu.Unlock()
	if down {
		return "", nil
	}
	rctx, cancel := context.WithTimeout(ctx, answerReadWait)
	etag, body, ok, err := s.store.StoredAnswer(rctx, s.api, key, path)
	cancel()
	if err != nil {
		if ctx.Err() == nil { // not the caller giving up
			s.failed("read", err)
		}
		return "", nil
	}
	// Only what the memory cache would keep, and a body that decodes.
	if !ok || etag == "" || len(body) > maxCachedBody || !json.Valid(body) {
		return "", nil
	}
	return etag, body
}

// failed notes the store failing: it isn't read for answerDownWait, and a
// warning is logged unless one was in the last answerWarnEvery.
func (s *StoredAnswers) failed(what string, err error) {
	now := s.client.now()
	s.mu.Lock()
	s.downUntil = now.Add(answerDownWait)
	warn := s.warned.IsZero() || !now.Before(s.warned.Add(answerWarnEvery))
	if warn {
		s.warned = now
	}
	s.mu.Unlock()
	if warn {
		s.client.log().Warn("github: couldn't "+what+" the stored GitHub answers; reading GitHub without them", "err", err)
	}
}

// put queues an answer the memory cache kept, to be written. When the
// queue is full the answer isn't stored (it is still in memory).
func (s *StoredAnswers) put(key, path, etag string, body []byte, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key + "\n" + path
	if p := s.pending[k]; p != nil {
		s.pbytes += len(body) - len(p.body)
		p.etag, p.body, p.saved, p.used = etag, body, now, now
		return
	}
	if len(s.pending) >= maxCached || s.pbytes+len(body) > maxCacheBytes {
		return
	}
	s.pending[k] = &pendingAnswer{installation: key, path: path, etag: etag, body: body, saved: now, used: now}
	s.pbytes += len(body)
}

// forget drops the queued answers for keys (installation + "\n" + path),
// which the memory cache just dropped, so the queue never keeps a body
// alive that memory let go: the queue only holds bodies memory holds too.
// A use queued for them stays (it holds no body).
func (s *StoredAnswers) forget(keys []string) {
	if len(keys) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, k := range keys {
		if p := s.pending[k]; p != nil && p.etag != "" {
			s.pbytes -= len(p.body)
			delete(s.pending, k)
		}
	}
}

// touch queues a use of the answer for path (a 304 served from it).
func (s *StoredAnswers) touch(key, path string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key + "\n" + path
	if p := s.pending[k]; p != nil {
		p.used = now
		return
	}
	if len(s.pending) >= maxCached {
		return
	}
	s.pending[k] = &pendingAnswer{installation: key, path: path, used: now}
}

// Run writes the queued answers about every Every until ctx ends.
func (s *StoredAnswers) Run(ctx context.Context) {
	every := s.Every
	if every <= 0 {
		every = answerSaveEvery
	}
	for {
		d := every*3/4 + s.spread(every/2)
		if !s.sleep(ctx, d) {
			return
		}
		s.Save(ctx)
	}
}

// Save writes the queued answers and uses now. On failure they are
// dropped: the answers are still in memory, and the next 200 queues them
// again.
func (s *StoredAnswers) Save(ctx context.Context) error {
	s.save.Lock()
	defer s.save.Unlock()
	now := s.client.now()
	s.mu.Lock()
	pending := s.pending
	s.pending, s.pbytes = map[string]*pendingAnswer{}, 0
	s.mu.Unlock()
	if len(pending) == 0 {
		return nil
	}
	var put, used []StoredAnswer
	for _, p := range pending {
		a := StoredAnswer{API: s.api, Installation: p.installation, Path: p.path, Used: p.used}
		if p.etag == "" {
			used = append(used, a)
			continue
		}
		a.ETag, a.Body, a.Saved = p.etag, p.body, p.saved
		put = append(put, a)
	}
	err := s.store.SaveAnswers(ctx, put, used, now)
	if err != nil && ctx.Err() == nil {
		s.failed("save", err)
	}
	return err
}

// Stop writes the queued answers a last time; ctx bounds the write.
func (s *StoredAnswers) Stop(ctx context.Context) {
	s.Save(ctx)
}
