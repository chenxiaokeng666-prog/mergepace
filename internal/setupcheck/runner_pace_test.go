package setupcheck

import (
	"context"
	"sync"
	"testing"
	"time"
)

// paceRun runs r for rounds rounds of 15 minutes on a fake clock that moves
// one round at each listing, and gives the reads of each repository.
func paceRun(t *testing.T, r *Runner, h *fakeHost, rounds int) map[string]int {
	t.Helper()
	c := &fakeClock{now: runAt}
	noStart(r)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c.stopAfter, c.cancel = rounds, cancel
	r.Now, r.After = c.Now, c.After
	h.onRepos = func() { c.Advance(15 * time.Minute); c.listed() }
	done := make(chan struct{})
	go func() { r.Run(ctx); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run didn't stop")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	n := map[string]int{}
	for _, repo := range h.reads {
		n[repo]++
	}
	return n
}

// Each repository is checked on its own pace: busy every round, a quiet one
// every 3 hours, a stopped one not at all (#3891).
func TestRunnerFollowsEachRepositorysPace(t *testing.T) {
	h := &fakeHost{repos: []string{"acme/busy", "acme/quiet", "acme/stopped"}}
	r := &Runner{Host: h, Pace: func(repo string) (time.Duration, bool) {
		switch repo {
		case "acme/busy":
			return 15 * time.Minute, false
		case "acme/quiet":
			return 3 * time.Hour, false
		}
		return 0, true
	}}
	// 24 rounds of 15 minutes: 6 hours.
	got := paceRun(t, r, h, 24)
	if got["acme/busy"] < 23 {
		t.Errorf("busy repository read %d times in 24 rounds, want every round", got["acme/busy"])
	}
	if n := got["acme/quiet"]; n < 2 || n > 3 {
		t.Errorf("quiet repository read %d times in 6 hours, want 2 or 3 (every 3 hours)", n)
	}
	if n := got["acme/stopped"]; n != 0 {
		t.Errorf("stopped repository read %d times, want none", n)
	}
}

// A page visit or an agent call starts a stopped repository again.
func TestRunnerReadsAStoppedRepositoryOnceItStartsAgain(t *testing.T) {
	h := &fakeHost{repos: []string{"acme/a"}}
	stopped := true
	var mu sync.Mutex
	r := &Runner{Host: h, Pace: func(string) (time.Duration, bool) {
		mu.Lock()
		defer mu.Unlock()
		return 15 * time.Minute, stopped
	}}
	h.onRead = func(string) {}
	if got := paceRun(t, r, h, 4); got["acme/a"] != 0 {
		t.Fatalf("stopped: read %d times", got["acme/a"])
	}
	mu.Lock()
	stopped = false
	mu.Unlock()
	h2 := &fakeHost{repos: []string{"acme/a"}}
	r.Host = h2
	if got := paceRun(t, r, h2, 4); got["acme/a"] < 3 {
		t.Fatalf("started again: read %d times in 4 rounds", got["acme/a"])
	}
}

// Without the hook a repository is checked every round, as before; a pace
// shorter than Every counts as Every.
func TestRunnerWithoutPaceChecksEveryRound(t *testing.T) {
	h := &fakeHost{repos: []string{"acme/a"}}
	if got := paceRun(t, &Runner{Host: h}, h, 8); got["acme/a"] < 7 {
		t.Errorf("without Pace: %d reads in 8 rounds, want every round", got["acme/a"])
	}
	h = &fakeHost{repos: []string{"acme/a"}}
	r := &Runner{Host: h, Pace: func(string) (time.Duration, bool) { return time.Minute, false }}
	if got := paceRun(t, r, h, 8); got["acme/a"] < 7 || got["acme/a"] > 9 {
		t.Errorf("pace under Every: %d reads in 8 rounds, want one a round", got["acme/a"])
	}
}
