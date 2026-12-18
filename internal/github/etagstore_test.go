package github

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
)

// memAnswers is an AnswerStore in memory, shared by "copies".
type memAnswers struct {
	mu    sync.Mutex
	rows  map[string]StoredAnswer // by api + "\n" + installation + "\n" + path
	reads atomic.Int32
	fail  atomic.Bool
}

func (m *memAnswers) StoredAnswer(_ context.Context, api, inst, path string) (string, []byte, bool, error) {
	m.reads.Add(1)
	if m.fail.Load() {
		return "", nil, false, errors.New("database down")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.rows[api+"\n"+inst+"\n"+path]
	return a.ETag, a.Body, ok, nil
}

func (m *memAnswers) SaveAnswers(_ context.Context, put, used []StoredAnswer, _ time.Time) error {
	if m.fail.Load() {
		return errors.New("database down")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rows == nil {
		m.rows = map[string]StoredAnswer{}
	}
	for _, a := range put {
		m.rows[a.API+"\n"+a.Installation+"\n"+a.Path] = a
	}
	for _, a := range used {
		k := a.API + "\n" + a.Installation + "\n" + a.Path
		if r, ok := m.rows[k]; ok && a.Used.After(r.Used) {
			r.Used = a.Used
			m.rows[k] = r
		}
	}
	return nil
}

func (m *memAnswers) row(api, inst, path string) (StoredAnswer, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.rows[api+"\n"+inst+"\n"+path]
	return a, ok
}

// etagServer is a fake GitHub: each repository's answer has a fixed ETag,
// a matching If-None-Match gets a 304, and the If-None-Match each request
// sent is recorded.
type etagServer struct {
	*httptest.Server
	mu   sync.Mutex
	sent []string // If-None-Match of each request, in order
}

func newETagServer(t *testing.T) *etagServer {
	s := &etagServer{}
	s.Server = githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/repos/")
		etag := `"v1-` + name + `"`
		s.mu.Lock()
		s.sent = append(s.sent, r.Header.Get("If-None-Match"))
		s.mu.Unlock()
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", etag)
		w.Write([]byte(`{"id":7,"full_name":"` + name + `","default_branch":"main"}`))
	}))
	return s
}

func (s *etagServer) lastSent() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sent[len(s.sent)-1]
}

func appClient(srv *etagServer, clk *safeClock, log *slog.Logger) *Client {
	return &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv.Server), Now: clk.now, Log: log,
		RepoToken: func(_ context.Context, owner, _ string) (string, error) { return "secret-token-" + owner, nil }}
}

// #3162: a new copy (a fresh client, the same store) asks a repeat read
// with If-None-Match from the stored ETag, serves GitHub's 304 from the
// stored body, and counts it as an answer from the cache, in the hourly
// line too. No token is stored.
func TestStoredAnswersStartWarm(t *testing.T) {
	t.Parallel()
	srv := newETagServer(t)
	store := &memAnswers{}
	clk := &safeClock{t: time.Date(2026, 11, 21, 10, 15, 0, 0, time.UTC)}
	ctx := context.Background()

	first := appClient(srv, clk, quiet)
	k1 := first.KeepAnswers(store)
	if r, err := first.GetRepo(ctx, "acme", "app"); err != nil || r.FullName != "acme/app" {
		t.Fatalf("first read: %+v %v", r, err)
	}
	if store.reads.Load() != 1 {
		t.Fatalf("store read %d times on a memory miss; want 1", store.reads.Load())
	}
	if _, ok := store.row(k1.api, "installation:acme", "/repos/acme/app"); ok {
		t.Fatal("an answer was written on the request path, not behind it")
	}
	if err := k1.Save(ctx); err != nil {
		t.Fatal(err)
	}
	row, ok := store.row(k1.api, "installation:acme", "/repos/acme/app")
	if !ok || row.ETag != `"v1-acme/app"` {
		t.Fatalf("stored row %+v, %v", row, ok)
	}
	for _, a := range store.rows {
		if bytes.Contains(a.Body, []byte("secret-token")) || strings.Contains(a.ETag+a.Path+a.Installation+a.API, "secret-token") {
			t.Fatalf("a token was stored: %+v", a)
		}
	}

	// A new copy: empty memory, same store.
	var buf bytes.Buffer
	var mu sync.Mutex
	log := slog.New(slog.NewTextHandler(writerFunc(func(p []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return buf.Write(p) }), nil))
	clk.set(clk.now().Add(5 * time.Minute))
	second := appClient(srv, clk, log)
	k2 := second.KeepAnswers(store)
	r, err := second.GetRepo(ctx, "acme", "app")
	if err != nil || r.ID != 7 || r.FullName != "acme/app" {
		t.Fatalf("new copy's read: %+v %v", r, err)
	}
	if got := srv.lastSent(); got != `"v1-acme/app"` {
		t.Fatalf("new copy sent If-None-Match %q; want the stored ETag", got)
	}
	if _, cached, _, _, _, _, _ := second.APIUse("acme", "app"); cached != 1 {
		t.Fatalf("answers from the cache: %d; want 1", cached)
	}
	// Kept in memory now: the next read doesn't ask the store again.
	before := store.reads.Load()
	if _, err := second.GetRepo(ctx, "acme", "app"); err != nil {
		t.Fatal(err)
	}
	if store.reads.Load() != before {
		t.Fatal("a stored answer found once was read from the store again")
	}
	// The use is written behind.
	if err := k2.Save(ctx); err != nil {
		t.Fatal(err)
	}
	if row, _ := store.row(k2.api, "installation:acme", "/repos/acme/app"); !row.Used.Equal(clk.now()) {
		t.Fatalf("use not noted: used %v, want %v", row.Used, clk.now())
	}
	// The hourly line counts the stored answers' 304s as from the cache.
	clk.set(clk.now().Add(time.Hour))
	second.GetRepo(ctx, "acme", "app")
	mu.Lock()
	line := buf.String()
	mu.Unlock()
	if !strings.Contains(line, "calls last hour") || !strings.Contains(line, "from_cache=2") {
		t.Fatalf("hourly line: %q; want from_cache=2", line)
	}
}

// #3162: an answer stored for one installation (or another API address,
// or the plain token) is never used for another's request.
func TestStoredAnswersPerInstallation(t *testing.T) {
	t.Parallel()
	srv := newETagServer(t)
	clk := &safeClock{t: time.Date(2026, 11, 21, 10, 15, 0, 0, time.UTC)}
	ctx := context.Background()
	store := &memAnswers{rows: map[string]StoredAnswer{}}
	api := strings.ToLower(srv.URL)
	stored := func(apiAddr, inst, path string) {
		store.rows[apiAddr+"\n"+inst+"\n"+path] = StoredAnswer{API: apiAddr, Installation: inst, Path: path,
			ETag: `"v1-acme/app"`, Body: []byte(`{"id":99,"full_name":"wrong/answer"}`)}
	}
	// acme's ETag and answer, kept under every key but acme's own.
	stored(api, "installation:other", "/repos/acme/app")
	stored(api, "token", "/repos/acme/app")
	stored("https://ghe.example", "installation:acme", "/repos/acme/app")
	stored(api, "installation:acme", "/repos/other/app")

	c := appClient(srv, clk, quiet)
	c.KeepAnswers(store)
	for _, repo := range []string{"acme", "other"} {
		r, err := c.GetRepo(ctx, repo, "app")
		if err != nil || r.FullName != repo+"/app" {
			t.Fatalf("%s: %+v %v", repo, r, err)
		}
		if got := srv.lastSent(); got != "" {
			t.Fatalf("%s's read sent If-None-Match %q from another installation's answer", repo, got)
		}
	}
	// With a plain token, the App's installations' answers aren't used.
	store.rows = map[string]StoredAnswer{}
	stored(api, "installation:acme", "/repos/acme/app")
	tc := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv.Server), Now: clk.now, Log: quiet, Token: "t"}
	tc.KeepAnswers(store)
	if r, err := tc.GetRepo(ctx, "acme", "app"); err != nil || r.FullName != "acme/app" {
		t.Fatalf("token: %+v %v", r, err)
	}
	if got := srv.lastSent(); got != "" {
		t.Fatalf("a token read sent If-None-Match %q from an installation's answer", got)
	}
}

// #3162: with the database down calls still work, without If-None-Match;
// the store rests after a failure, and a warning is logged at most once a
// minute.
func TestStoredAnswersDatabaseDown(t *testing.T) {
	t.Parallel()
	srv := newETagServer(t)
	store := &memAnswers{}
	store.fail.Store(true)
	clk := &safeClock{t: time.Date(2026, 11, 21, 10, 15, 0, 0, time.UTC)}
	var warns atomic.Int32
	log := slog.New(slog.NewTextHandler(writerFunc(func(p []byte) (int, error) {
		if bytes.Contains(p, []byte("level=WARN")) && bytes.Contains(p, []byte("stored GitHub answers")) {
			warns.Add(1)
		}
		return len(p), nil
	}), nil))
	c := appClient(srv, clk, log)
	k := c.KeepAnswers(store)
	ctx := context.Background()
	read := func(repo string) {
		t.Helper()
		r, err := c.GetRepo(ctx, repo, "app")
		if err != nil || r.FullName != repo+"/app" {
			t.Fatalf("%s: %+v %v", repo, r, err)
		}
		if got := srv.lastSent(); got != "" {
			t.Fatalf("%s: sent If-None-Match %q", repo, got)
		}
	}
	read("a")
	if store.reads.Load() != 1 || warns.Load() != 1 {
		t.Fatalf("reads %d, warnings %d; want 1 and 1", store.reads.Load(), warns.Load())
	}
	read("b") // resting: the store isn't asked
	if store.reads.Load() != 1 {
		t.Fatalf("the store was read %d times while resting", store.reads.Load())
	}
	clk.set(clk.now().Add(answerDownWait))
	read("c") // asked again, fails again: no second warning within the minute
	if store.reads.Load() != 2 || warns.Load() != 1 {
		t.Fatalf("reads %d, warnings %d; want 2 and 1", store.reads.Load(), warns.Load())
	}
	if err := k.Save(ctx); err == nil || warns.Load() != 1 {
		t.Fatalf("save: %v, warnings %d; want an error and still 1", err, warns.Load())
	}
	clk.set(clk.now().Add(time.Minute))
	read("d")
	if warns.Load() != 2 {
		t.Fatalf("warnings %d a minute later; want 2", warns.Load())
	}
	// Back up: the next miss reads it again.
	store.fail.Store(false)
	clk.set(clk.now().Add(answerDownWait))
	read("e")
	if store.reads.Load() != 4 {
		t.Fatalf("reads %d after the database came back; want 4", store.reads.Load())
	}
}

// A stored answer that isn't usable (too big, no ETag, not JSON) is
// ignored, and the queue waiting to be written stays bounded.
func TestStoredAnswersBounds(t *testing.T) {
	t.Parallel()
	srv := newETagServer(t)
	clk := &safeClock{t: time.Date(2026, 11, 21, 10, 15, 0, 0, time.UTC)}
	api := strings.ToLower(srv.URL)
	store := &memAnswers{rows: map[string]StoredAnswer{}}
	put := func(repo, etag string, body []byte) {
		p := "/repos/" + repo + "/app"
		store.rows[api+"\ninstallation:"+repo+"\n"+p] = StoredAnswer{ETag: etag, Body: body}
	}
	put("big", `"v1-big/app"`, append([]byte(`"`), append(bytes.Repeat([]byte("x"), maxCachedBody), '"')...))
	put("bad", `"v1-bad/app"`, []byte(`{"id":`))
	put("none", "", []byte(`{}`))
	c := appClient(srv, clk, quiet)
	k := c.KeepAnswers(store)
	for _, repo := range []string{"big", "bad", "none"} {
		if r, err := c.GetRepo(context.Background(), repo, "app"); err != nil || r.FullName != repo+"/app" {
			t.Fatalf("%s: %+v %v", repo, r, err)
		}
		if got := srv.lastSent(); got != "" {
			t.Fatalf("%s: an unusable stored answer was used (If-None-Match %q)", repo, got)
		}
	}

	size := func() (n, b int) {
		k.mu.Lock()
		defer k.mu.Unlock()
		n, b = len(k.pending), k.pbytes
		k.pending, k.pbytes = map[string]*pendingAnswer{}, 0
		return n, b
	}
	size()
	now := clk.now()
	for i := 0; i < maxCached+10; i++ {
		k.put("installation:a", "/repos/a/b/x"+strconv.Itoa(i), `"e"`, []byte(`{}`), now)
		k.touch("installation:a", "/repos/a/b/t"+strconv.Itoa(i), now)
	}
	if n, _ := size(); n != maxCached {
		t.Fatalf("queue holds %d answers; want %d", n, maxCached)
	}
	big := make([]byte, maxCachedBody)
	for i := 0; i < maxCacheBytes/maxCachedBody+5; i++ {
		k.put("installation:b", "/repos/b/c/"+strconv.Itoa(i), `"e"`, big, now)
	}
	if _, b := size(); b != maxCacheBytes {
		t.Fatalf("queue holds %d bytes; want %d", b, maxCacheBytes)
	}
}

// jobsServer is a fake GitHub for run attempts' jobs: every path has an
// ETag and a body (the jobs' status), a matching If-None-Match gets a 304,
// and each request is recorded.
type jobsServer struct {
	*httptest.Server
	mu   sync.Mutex
	reqs []string // path + " " + If-None-Match, in order
	done map[string]bool
}

func newJobsServer(t *testing.T) *jobsServer {
	s := &jobsServer{done: map[string]bool{}}
	s.Server = githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.reqs = append(s.reqs, r.URL.Path+" "+r.Header.Get("If-None-Match"))
		done := s.done[r.URL.Path]
		s.mu.Unlock()
		etag := `"` + r.URL.Path + `-running"`
		status := "in_progress"
		if done {
			etag, status = `"`+r.URL.Path+`-done"`, "completed"
		}
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", etag)
		w.Write([]byte(`{"total_count":2,"jobs":[{"id":1,"status":"completed","conclusion":"success"},{"id":2,"status":"` + status + `","conclusion":"success"}]}`))
	}))
	return s
}

func (s *jobsServer) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.reqs)
}

func (s *jobsServer) finish(path string) {
	s.mu.Lock()
	s.done[path] = true
	s.mu.Unlock()
}

func (s *jobsServer) client(clk *safeClock, token bool) *Client {
	c := &Client{BaseURL: s.URL, HTTP: githubtest.HTTP(s.Server), Now: clk.now, Log: quiet}
	if token {
		c.RepoToken = func(_ context.Context, owner, _ string) (string, error) { return "secret-token-" + owner, nil }
	}
	return c
}

// #3695: a finished attempt's jobs are asked of GitHub once; a new copy
// with the same store asks nothing and counts it as from the cache, and an
// attempt with a job not completed is asked each time with If-None-Match.
func TestFinishedAttemptJobsReadOnce(t *testing.T) {
	t.Parallel()
	srv := newJobsServer(t)
	store := &memAnswers{}
	clk := &safeClock{t: time.Date(2026, 11, 22, 10, 15, 0, 0, time.UTC)}
	ctx := context.Background()
	const a1 = "/repos/acme/app/actions/runs/9/attempts/1/jobs"
	srv.finish(a1)

	first := srv.client(clk, true)
	k1 := first.KeepAnswers(store)
	for i := 0; i < 3; i++ {
		jobs, all, err := first.RunJobs(ctx, "acme", "app", 9, 1)
		if err != nil || !all || len(jobs) != 2 || jobs[1].Status != "completed" {
			t.Fatalf("read %d: %+v %v %v", i, jobs, all, err)
		}
	}
	if n := srv.count(); n != 1 {
		t.Fatalf("a finished attempt was asked of GitHub %d times; want 1", n)
	}
	if err := k1.Save(ctx); err != nil {
		t.Fatal(err)
	}

	// A new copy, same database: no request at all, even for a used-up limit's sake.
	second := srv.client(clk, true)
	k2 := second.KeepAnswers(store)
	if jobs, _, err := second.RunJobs(ctx, "acme", "app", 9, 1); err != nil || len(jobs) != 2 {
		t.Fatalf("new copy: %+v %v", jobs, err)
	}
	if n := srv.count(); n != 1 {
		t.Fatalf("a new copy asked GitHub (%d requests in all); want none", n)
	}
	if _, cached, _, _, _, _, _ := second.APIUse("acme", "app"); cached != 1 {
		t.Fatalf("answers counted from the cache: %d; want 1", cached)
	}
	if err := k2.Save(ctx); err != nil {
		t.Fatal(err)
	}
	if row, _ := store.row(k2.api, "installation:acme", a1+"?per_page=100"); !row.Used.Equal(clk.now()) {
		t.Fatalf("use not noted: %v", row.Used)
	}

	// Another installation (here the plain token) never uses it.
	other := srv.client(clk, false)
	other.KeepAnswers(store)
	if _, _, err := other.RunJobs(ctx, "acme", "app", 9, 1); err != nil {
		t.Fatal(err)
	}
	if n := srv.count(); n != 2 {
		t.Fatalf("another installation's read made %d requests in all; want 2", n)
	}

	// An attempt still running is asked each time, with If-None-Match; a
	// rerun's new attempt has a path of its own and is read fresh.
	const a2 = "/repos/acme/app/actions/runs/9/attempts/2/jobs"
	before := srv.count()
	for i := 0; i < 2; i++ {
		if _, _, err := second.RunJobs(ctx, "acme", "app", 9, 2); err != nil {
			t.Fatal(err)
		}
	}
	if n := srv.count() - before; n != 2 {
		t.Fatalf("a running attempt made %d requests; want 2", n)
	}
	if got := srv.reqs[len(srv.reqs)-1]; got != a2+` "`+a2+`-running"` {
		t.Fatalf("running attempt's second read sent %q; want its ETag", got)
	}
	srv.finish(a2)
	for i := 0; i < 3; i++ {
		if _, _, err := second.RunJobs(ctx, "acme", "app", 9, 2); err != nil {
			t.Fatal(err)
		}
	}
	if n := srv.count() - before; n != 3 { // one more to learn it finished, then none
		t.Fatalf("attempt that finished made %d requests in all; want 3", n)
	}

	// The latest-attempt path is never final: a rerun changes it.
	before = srv.count()
	srv.finish("/repos/acme/app/actions/runs/9/jobs")
	for i := 0; i < 3; i++ {
		if _, _, err := second.RunJobs(ctx, "acme", "app", 9, 0); err != nil {
			t.Fatal(err)
		}
	}
	if n := srv.count() - before; n != 3 {
		t.Fatalf("latest-attempt path made %d requests; want 3", n)
	}
}

// #3695: with the database down a finished attempt's jobs are read as
// before, with no error from the cache.
func TestFinishedAttemptJobsDatabaseDown(t *testing.T) {
	t.Parallel()
	srv := newJobsServer(t)
	store := &memAnswers{}
	store.fail.Store(true)
	clk := &safeClock{t: time.Date(2026, 11, 22, 10, 15, 0, 0, time.UTC)}
	srv.finish("/repos/acme/app/actions/runs/9/attempts/1/jobs")
	c := srv.client(clk, true)
	c.KeepAnswers(store)
	for i := 0; i < 2; i++ {
		if jobs, _, err := c.RunJobs(context.Background(), "acme", "app", 9, 1); err != nil || len(jobs) != 2 {
			t.Fatalf("read %d: %+v %v", i, jobs, err)
		}
	}
	if n := srv.count(); n != 1 {
		t.Fatalf("%d requests; want 1 (kept in memory)", n)
	}
}
