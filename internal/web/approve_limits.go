package web

import (
	"container/list"
	"strings"
	"sync"
	"time"
)

// approveLimits are one server's limits on approvals' log lines and notes
// (Server.approveLimits), its own so servers (and tests) don't share
// their caps (#2146). Each log limit keeps its line to one a minute per
// repository: the merge rules check reads these for every approving
// session of every pull request, so a database outage would otherwise
// repeat them on every call. Each has its own limit, so one doesn't hide
// the others (#1750).
type approveLimits struct {
	once sync.Once
	// history: "claim history unavailable".
	history *warnLimiter
	// approvals: "couldn't read approvals made through Mergepace".
	approvals *warnLimiter
	// keys and launchers: "couldn't check the access keys" and "couldn't
	// read the launchers" behind those approvals.
	keys, launchers *warnLimiter
	// starts: "couldn't read the start an approval names" (#2067).
	starts *warnLimiter
	// refused: the recorded account refusals (refusedNotes).
	refused *repoNotes
	// unanswered: the reviewer starts whose approval key couldn't be
	// checked because GitHub didn't answer (keyUnanswered, #3144).
	unanswered *repoNotes
}

// approveLimits is s's approveLimits, made on first use. They are kept
// with the hand-outs' memo (Server.handOuts), which every server has, so
// reaching them creates nothing else (#2146).
func (s *Server) approveLimits() *approveLimits {
	l := &s.handOuts.limits
	l.once.Do(func() {
		l.history = &warnLimiter{every: time.Minute, max: maxHistoryWarnings}
		l.approvals = &warnLimiter{every: time.Minute, max: maxHistoryWarnings}
		l.keys = &warnLimiter{every: time.Minute, max: maxHistoryWarnings}
		l.launchers = &warnLimiter{every: time.Minute, max: maxHistoryWarnings}
		l.starts = &warnLimiter{every: time.Minute, max: maxHistoryWarnings}
		l.refused = &repoNotes{every: time.Hour, perRepo: refusedNotesPerRepo, repos: maxHistoryWarnings}
		l.unanswered = &repoNotes{every: keyUnansweredFor, perRepo: refusedNotesPerRepo, repos: maxHistoryWarnings}
	})
	return l
}

// maxHistoryWarnings bounds the repositories remembered by each limit.
const maxHistoryWarnings = 1000

// refusedNotesPerRepo bounds the refusals refusedNotes remembers for one
// repository, so a busy one doesn't push out another's (#2146).
const refusedNotesPerRepo = 200

// repoNotes remembers keys noted less than every ago, by repository
// (names compared without case): at most perRepo keys for each, and at
// most repos repositories. When a repository is full, its keys noted
// more than every ago go, then the one noted longest ago; when the
// repositories are, those with nothing noted within every go, then the
// one noted in longest ago. A note forgotten only costs a lookup again.
// Safe for concurrent use.
type repoNotes struct {
	every          time.Duration
	perRepo, repos int

	mu     sync.Mutex
	byRepo map[string]*repoNote
	// order holds byRepo's repositories (*repoNote), the one noted in
	// longest ago first, so making room for one more takes constant time
	// (amortized), not a scan of every key (#2205).
	order *list.List
}

// repoNote is one repository's notes: when each key was noted, and the
// newest of those times.
type repoNote struct {
	repo   string
	keys   map[string]time.Time
	newest time.Time
	el     *list.Element // in repoNotes.order
}

// seen reports whether key was noted for repo less than n.every before now.
func (n *repoNotes) seen(repo, key string, now time.Time) bool {
	r := strings.ToLower(strings.TrimSpace(repo))
	n.mu.Lock()
	defer n.mu.Unlock()
	rn := n.byRepo[r]
	if rn == nil {
		return false
	}
	at, ok := rn.keys[key]
	return ok && now.Sub(at) < n.every && !now.Before(at)
}

// note notes key for repo at now.
func (n *repoNotes) note(repo, key string, now time.Time) {
	r := strings.ToLower(strings.TrimSpace(repo))
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.byRepo == nil {
		n.byRepo, n.order = map[string]*repoNote{}, list.New()
	}
	rn, ok := n.byRepo[r]
	if !ok {
		if len(n.byRepo) >= n.repos {
			n.forgetRepo(now)
		}
		rn = &repoNote{repo: r, keys: map[string]time.Time{}}
		rn.el = n.order.PushBack(rn)
		n.byRepo[r] = rn
	}
	keys := rn.keys
	if _, ok := keys[key]; !ok && len(keys) >= n.perRepo {
		oldest, oldestAt, first := "", time.Time{}, true
		for k, at := range keys {
			if now.Sub(at) >= n.every {
				delete(keys, k)
				continue
			}
			if first || at.Before(oldestAt) {
				oldest, oldestAt, first = k, at, false
			}
		}
		if len(keys) >= n.perRepo && !first {
			delete(keys, oldest)
		}
	}
	keys[key] = now
	if now.After(rn.newest) {
		rn.newest = now
	}
	// Noted in last: to the back, so order stays by newest note.
	n.order.MoveToBack(rn.el)
}

// forgetRepo makes room for one more repository (under mu): those at the
// front of order with nothing noted within every go, then, if still full,
// the one noted in longest ago. Each repository is visited only as it
// goes, so it takes constant time per repository noted (#2205).
func (n *repoNotes) forgetRepo(now time.Time) {
	for el := n.order.Front(); el != nil; el = n.order.Front() {
		rn := el.Value.(*repoNote)
		if now.Sub(rn.newest) >= n.every {
			n.drop(rn) // nothing noted within every
			continue
		}
		// Noted in lately, and none after it longer ago: it goes only
		// if there is still no room.
		if len(n.byRepo) >= n.repos {
			n.drop(rn)
		}
		return
	}
}

// drop forgets repository rn (under mu).
func (n *repoNotes) drop(rn *repoNote) {
	n.order.Remove(rn.el)
	delete(n.byRepo, rn.repo)
}

// size is how many keys are remembered for repo, and how many
// repositories (for tests).
func (n *repoNotes) size(repo string) (keys, repos int) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if rn := n.byRepo[strings.ToLower(repo)]; rn != nil {
		keys = len(rn.keys)
	}
	return keys, len(n.byRepo)
}

// warnLimiter says whether a warning for a repository may be logged now:
// at most once per every, per server and repository (names compared without
// case). It remembers at most max repositories; when full, it forgets the
// ones logged more than every ago, then the one logged longest ago. Safe
// for concurrent use.
type warnLimiter struct {
	every time.Duration
	max   int

	mu   sync.Mutex
	last map[string]time.Time
}

func (w *warnLimiter) allow(repo string, now time.Time) bool {
	k := strings.ToLower(strings.TrimSpace(repo))
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.last == nil {
		w.last = map[string]time.Time{}
	}
	if at, ok := w.last[k]; ok && now.Sub(at) < w.every && !now.Before(at) {
		return false
	}
	if _, ok := w.last[k]; !ok && len(w.last) >= w.max {
		w.forget(now)
	}
	w.last[k] = now
	return true
}

// forget makes room for one more repository (under mu).
func (w *warnLimiter) forget(now time.Time) {
	var oldest string
	var oldestAt time.Time
	first := true
	for k, at := range w.last {
		if now.Sub(at) >= w.every {
			delete(w.last, k)
			continue
		}
		if first || at.Before(oldestAt) {
			oldest, oldestAt, first = k, at, false
		}
	}
	if len(w.last) >= w.max && !first {
		delete(w.last, oldest)
	}
}

// size is how many repositories are remembered (for tests).
func (w *warnLimiter) size() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.last)
}

// validHead is a commit SHA in hex (upper-case is read as lower-case).
func validHead(h string) bool {
	h = strings.ToLower(strings.TrimSpace(h))
	if len(h) < 4 || len(h) > 64 {
		return false
	}
	for _, c := range h {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
