package auth

import (
	"container/list"
	"sync"
	"time"
)

// Sessions kept in the database are read again every recheckAfter. Two
// things bound how far a copy trusts what it read:
//
//   - OutageMax: while the database doesn't answer, a saved session last
//     confirmed longer ago than this is refused (fail closed), so a
//     session signed out on another copy doesn't work for a whole outage.
//   - Ended: a sign-out on this copy is remembered for EndedFor, so a
//     database read that started before it can't put the session back in
//     memory.
const (
	OutageMax = 4 * recheckAfter
	// EndedFor outlasts any read of a session started before the sign-out
	// (each is bounded by dbTimeout).
	EndedFor = 2 * dbTimeout
	// endedMax bounds the sign-outs remembered at once; past it the oldest
	// goes first.
	endedMax = 1000
)

// Ended remembers the sessions signed out on this copy for EndedFor.
// Safe for concurrent use; the zero value is ready. Entries are kept in the
// order they were added, so it assumes now never goes back between calls.
type Ended struct {
	mu sync.Mutex
	recentSet
}

// Add remembers that session id was signed out at now. It keeps the ID's
// hash, so each entry has the same small size whatever the ID.
func (e *Ended) Add(id string, now time.Time) {
	h := hashID(id)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ttl, e.max = EndedFor, endedMax
	e.add(h, now)
}

// Has reports whether session id was signed out within EndedFor of now.
func (e *Ended) Has(id string, now time.Time) bool {
	h := hashID(id)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ttl, e.max = EndedFor, endedMax
	return e.has(h, now)
}

// recentSet remembers keys (session ID hashes) for ttl, at most max at
// once: past it, the oldest goes first. Entries are kept in the order they
// were added, so dropping the expired ones and, when full, the oldest
// takes time for each one dropped, not a scan; it assumes now never goes
// back between calls. With max 0 it keeps nothing. The zero value is
// empty; not safe for concurrent use.
type recentSet struct {
	ttl   time.Duration
	max   int
	at    map[string]*list.Element // key → its entry in order
	order list.List                // *recentEntry, oldest first
}

type recentEntry struct {
	key string
	at  time.Time
}

// add remembers key as of now; adding it again counts from now.
func (r *recentSet) add(key string, now time.Time) {
	if r.max <= 0 {
		return
	}
	if r.at == nil {
		r.at = map[string]*list.Element{}
	}
	r.forget(key)
	for el := r.order.Front(); el != nil && now.Sub(el.Value.(*recentEntry).at) >= r.ttl; el = r.order.Front() {
		r.drop(el)
	}
	for r.order.Len() >= r.max {
		r.drop(r.order.Front())
	}
	r.at[key] = r.order.PushBack(&recentEntry{key: key, at: now})
}

// has reports whether key was added within ttl of now.
func (r *recentSet) has(key string, now time.Time) bool {
	el, ok := r.at[key]
	return ok && now.Sub(el.Value.(*recentEntry).at) < r.ttl
}

// forget drops key, if kept.
func (r *recentSet) forget(key string) {
	if el, ok := r.at[key]; ok {
		r.drop(el)
	}
}

func (r *recentSet) drop(el *list.Element) {
	delete(r.at, el.Value.(*recentEntry).key)
	r.order.Remove(el)
}
