package route

import (
	"context"
	"sync"
	"testing"
	"time"
)

// reuseRouter is a router on f whose clock the test moves.
func reuseRouter(t *testing.T, f *fake) (*Router, func(time.Duration)) {
	t.Helper()
	r := newRouter(t, f)
	var mu sync.Mutex
	clock := now
	r.Now = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return clock
	}
	return r, func(d time.Duration) {
		mu.Lock()
		clock = clock.Add(d)
		mu.Unlock()
	}
}

func (f *fake) pullReads() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pulls
}

func dispatchStatus(t *testing.T, r *Router) {
	t.Helper()
	if _, err := r.Status(Dispatch(context.Background()), "acme/app"); err != nil {
		t.Fatal(err)
	}
}

// A dispatcher run (Dispatch) reuses the snapshot of the run a minute
// before when nothing happened since, so a quiet repository isn't read
// again in full on every tick (#3355); a webhook (Invalidate) or a
// snapshot older than dispatchReuse is read again.
func TestDispatchReusesSnapshot(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		after   time.Duration
		webhook bool
		reads   int
	}{
		{"quiet tick", 60 * time.Second, false, 1},
		{"just under 90 s", 89 * time.Second, false, 1},
		{"webhook between", 60 * time.Second, true, 2},
		{"91 s later", 91 * time.Second, false, 2},
	} {
		f := baseFake()
		r, move := reuseRouter(t, f)
		dispatchStatus(t, r)
		move(c.after)
		if c.webhook {
			r.Invalidate("acme/app")
		}
		dispatchStatus(t, r)
		if got := f.pullReads(); got != c.reads {
			t.Errorf("%s: %d snapshot reads, want %d", c.name, got, c.reads)
		}
	}
}

// Only a dispatcher run reuses for longer: a Fresh Status, Next and Claim
// read again once the snapshot is older than CacheFor, even with a
// Dispatch ctx, and a CacheFor below zero still reuses nothing.
func TestOnlyDispatchReusesPastCacheFor(t *testing.T) {
	t.Parallel()
	ctx := Dispatch(context.Background())
	for _, c := range []struct {
		name string
		call func(*Router) error
	}{
		{"fresh status", func(r *Router) error {
			_, err := r.Status(Fresh(context.Background()), "acme/app")
			return err
		}},
		{"next", func(r *Router) error {
			_, err := r.Next(ctx, "acme/app", "octo/builder-1")
			return err
		}},
		{"claim", func(r *Router) error {
			_, err := r.Claim(ctx, "acme/app", "octo/builder-1", "#10", nil)
			return err
		}},
	} {
		f := baseFake()
		r, move := reuseRouter(t, f)
		dispatchStatus(t, r)
		move(61 * time.Second) // past CacheFor (a minute), within dispatchReuse
		if err := c.call(r); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := f.pullReads(); got != 2 {
			t.Errorf("%s: %d snapshot reads, want 2 (read again after CacheFor)", c.name, got)
		}
	}

	f := baseFake()
	r, _ := reuseRouter(t, f)
	r.CacheFor = -1
	dispatchStatus(t, r)
	dispatchStatus(t, r)
	if got := f.pullReads(); got != 2 {
		t.Errorf("CacheFor -1: %d snapshot reads, want 2", got)
	}
}
