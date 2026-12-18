package integration

import (
	"fmt"
	"math/rand/v2"
	"sort"
	"sync"
	"time"
)

// State is how a target of an integration is doing.
type State string

// The states.
const (
	Working     State = "working"
	Slow        State = "slow"        // it answers, but slower than SlowAfter
	Unavailable State = "unavailable" // its last call got no usable answer
)

// Health defaults.
const (
	DefaultSlowAfter  = 5 * time.Second
	DefaultMaxTargets = 10000
	// LongestBackoff is the longest a target that keeps failing waits
	// between calls.
	LongestBackoff = 15 * time.Minute
	// firstBackoff is the wait after the second failure in a row (the
	// first failure is tried again at the next call); it doubles with each
	// failure after that.
	firstBackoff = 30 * time.Second
)

// Status is one target's health.
type Status struct {
	State State
	// Since is when it became unavailable (Unavailable only).
	Since time.Time
	// Reason is the last failure, in plain words, e.g. "no answer in time"
	// (Unavailable only).
	Reason string
	// Failures is how many calls in a row failed.
	Failures int
	// RetryAt is when a call may be made again (Unavailable only).
	RetryAt time.Time
}

// String is the status as pages show it: "working", "slow", or
// "unavailable since Nov 1, 14:02 UTC (no answer in time)".
func (s Status) String() string {
	if s.State == Unavailable {
		return fmt.Sprintf("unavailable since %s (%s)", s.Since.UTC().Format("Jan 2, 15:04 UTC"), s.Reason)
	}
	if s.State == "" {
		return string(Working)
	}
	return string(s.State)
}

// Health keeps, in memory, how each integration's targets (a host, a
// project …) answer: working, slow, or unavailable since when and why.
// Callers read it to fall back and to say so on pages. A target that keeps
// failing is backed off: after the second failure in a row, Client waits
// 30 seconds before calling it again, doubling with each failure up to
// LongestBackoff, with jitter so many targets don't come back at once.
//
// It holds at most MaxTargets targets, forgetting working ones first. A
// restart forgets everything, which only means one more try. The zero
// value is ready to use and safe for concurrent use; a nil *Health
// records nothing.
type Health struct {
	// SlowAfter is how long an answer may take before the target is
	// slow; DefaultSlowAfter when 0.
	SlowAfter time.Duration
	// MaxTargets bounds the targets held; DefaultMaxTargets when 0.
	MaxTargets int

	mu sync.Mutex
	m  map[healthKey]*healthEntry
}

type healthKey struct{ name, target string }

type healthEntry struct {
	st   Status
	seen time.Time // last call
}

// Get returns the status of an integration's target; Working when it was
// never called (or was forgotten).
func (h *Health) Get(name, target string) Status {
	if h == nil {
		return Status{State: Working}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if e, ok := h.m[healthKey{name, target}]; ok {
		return e.st
	}
	return Status{State: Working}
}

// Snapshot returns every target's status of the integration name, by
// target.
func (h *Health) Snapshot(name string) map[string]Status {
	out := map[string]Status{}
	if h == nil {
		return out
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for k, e := range h.m {
		if k.name == name {
			out[k.target] = e.st
		}
	}
	return out
}

// Record notes a call to name's target that started at at and took took:
// a failure when reason isn't "" (in plain words, e.g. "answered 503"),
// else an answer.
func (h *Health) Record(name, target string, at time.Time, took time.Duration, reason string) {
	h.record(name, target, at, took, reason)
}

func (h *Health) record(name, target string, at time.Time, took time.Duration, reason string) {
	if h == nil || target == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	k := healthKey{name, target}
	e := h.m[k]
	if e == nil {
		h.makeRoom()
		if h.m == nil {
			h.m = map[healthKey]*healthEntry{}
		}
		e = &healthEntry{}
		h.m[k] = e
	}
	end := at.Add(took)
	e.seen = end
	if reason == "" {
		slow := h.SlowAfter
		if slow <= 0 {
			slow = DefaultSlowAfter
		}
		e.st = Status{State: Working}
		if took > slow {
			e.st.State = Slow
		}
		return
	}
	if e.st.State != Unavailable {
		e.st = Status{State: Unavailable, Since: at}
	}
	e.st.Failures++
	e.st.Reason = reason
	e.st.RetryAt = end.Add(backoffAfter(e.st.Failures))
}

// backoffAfter is the wait after n failures in a row: none after the
// first, then 30 seconds doubling up to LongestBackoff, less up to a tenth
// at random.
func backoffAfter(n int) time.Duration {
	if n < 2 {
		return 0
	}
	d := firstBackoff << min(n-2, 16)
	if d > LongestBackoff || d <= 0 {
		d = LongestBackoff
	}
	return d - time.Duration(rand.Int64N(int64(d)/10+1))
}

// retryIn is how long a call to the target must wait (0: call now), with
// its status.
func (h *Health) retryIn(name, target string, now time.Time) (Status, time.Duration) {
	if h == nil {
		return Status{State: Working}, 0
	}
	st := h.Get(name, target)
	if st.State != Unavailable || !now.Before(st.RetryAt) {
		return st, 0
	}
	return st, st.RetryAt.Sub(now)
}

// makeRoom forgets targets when full (under mu): working and slow ones
// called longest ago first, then any called longest ago.
func (h *Health) makeRoom() {
	max := h.MaxTargets
	if max <= 0 {
		max = DefaultMaxTargets
	}
	if len(h.m) < max {
		return
	}
	type old struct {
		k    healthKey
		seen time.Time
		bad  bool
	}
	all := make([]old, 0, len(h.m))
	for k, e := range h.m {
		all = append(all, old{k, e.seen, e.st.State == Unavailable})
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].bad != all[j].bad {
			return !all[i].bad
		}
		return all[i].seen.Before(all[j].seen)
	})
	// Forget a tenth at once, so a full map isn't sorted on every call.
	drop := len(h.m) - max + 1 + max/10
	for i := 0; i < drop && i < len(all); i++ {
		delete(h.m, all[i].k)
	}
}
