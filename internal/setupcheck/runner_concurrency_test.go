package setupcheck

import (
	"context"
	"testing"
	"time"
)

func TestNeverMoreThanParallelAtOnce(t *testing.T) {
	var repos []string
	for i := 0; i < 10; i++ {
		repos = append(repos, "acme/r"+string(rune('a'+i)))
	}
	c := &fakeClock{now: runAt}
	h := &fakeHost{repos: repos, hold: make(chan struct{})}
	r := &Runner{Host: h, Parallel: 3}
	go func() {
		deadline := time.Now().Add(5 * time.Second)
		for h.inFlightNow() < 3 && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		time.Sleep(50 * time.Millisecond) // a fourth would start now if it could
		close(h.hold)
	}()
	runFor(t, r, h, c, 1)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.most != 3 {
		t.Fatalf("at most %d checks at once, want 3", h.most)
	}
	if len(h.reads) < len(repos) {
		t.Fatalf("%d reads, want every repository checked", len(h.reads))
	}
}

func TestRoundDoesntCheckARepositoryBeingRefreshed(t *testing.T) {
	c := &fakeClock{now: runAt}
	h := &fakeHost{repos: []string{"acme/a"}, hold: make(chan struct{})}
	r := &Runner{Host: h, Now: c.Now}
	refreshed := make(chan error, 1)
	go func() {
		_, err := r.Refresh(context.Background(), "acme/a")
		refreshed <- err
	}()
	for h.inFlightNow() < 1 {
		time.Sleep(time.Millisecond)
	}
	go func() {
		time.Sleep(50 * time.Millisecond) // the round waits for Refresh's lock
		close(h.hold)
	}()
	runFor(t, r, h, c, 1)
	if err := <-refreshed; err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.overlap {
		t.Fatal("one repository was read twice at once")
	}
	if len(h.reads) < 2 {
		t.Fatalf("%d reads, want Refresh's and the round's", len(h.reads))
	}
}

func TestCancelStopsEveryWorker(t *testing.T) {
	h := &fakeHost{repos: []string{"acme/a", "acme/b", "acme/c", "acme/d", "acme/e"}, hold: make(chan struct{})}
	c := &fakeClock{now: runAt, stopAfter: 100}
	r := &Runner{Host: h, Parallel: 4, Now: c.Now, After: c.After}
	noStart(r)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.Run(ctx); close(done) }()
	for h.inFlightNow() < 4 {
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run didn't stop")
	}
	if n := h.inFlightNow(); n != 0 {
		t.Fatalf("%d checks still running after Run returned", n)
	}
}
