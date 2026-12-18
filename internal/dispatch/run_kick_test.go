package dispatch

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mergepace/mergepace/internal/launcher"
)

func TestKickBurstIsOneRun(t *testing.T) {
	h := newHarness(t)
	h.addLauncher("l-builder00001", "acme/app", launcher.RoleBuilder)
	// The whole burst must land inside the delay, even on a slow runner under
	// -race; a kick after the run starts counts as a second run.
	h.runner.KickDelay = 500 * time.Millisecond
	h.runner.second = time.Hour // no backstop in this test
	// Loop lists the repositories as its first step, after it has started:
	// that list is the signal that kicks count from here.
	listed := make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		h.runner.Loop(ctx, func(context.Context) []string {
			select {
			case listed <- struct{}{}:
			default:
			}
			return nil
		})
		close(done)
	}()
	<-listed
	for i := 0; i < 50; i++ {
		h.runner.Kick("acme/app")
		h.runner.Kick("ACME/app")
	}
	h.runner.waitKicks()
	if n := h.calls.Load(); n != 1 {
		t.Fatalf("a burst of kicks made %d runs, want 1", n)
	}
	// A later kick is another run.
	h.runner.Kick("acme/app")
	h.runner.waitKicks()
	if n := h.calls.Load(); n != 2 {
		t.Fatalf("a later kick made %d runs in all, want 2", n)
	}
	cancel()
	<-done
	// After Loop ended, kicks do nothing.
	h.runner.Kick("acme/app")
	h.runner.waitKicks()
	if n := h.calls.Load(); n != 2 {
		t.Fatalf("a kick after Loop ended ran: %d runs", n)
	}
}

func TestKickWhileRunningRunsOnceMore(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.addLauncher("l-builder00001", "acme/app", launcher.RoleBuilder)
		h.runner.KickDelay = 10 * time.Millisecond
		h.runner.second = time.Hour
		release := make(chan struct{})
		inner := h.runner.RepoFacts
		h.runner.RepoFacts = func(ctx context.Context, repo string) (RepoFacts, error) {
			if h.calls.Load() == 0 {
				defer func() { <-release }()
			}
			return inner(ctx, repo)
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go h.runner.Loop(ctx, func(context.Context) []string { return nil })
		waitFor(t, func() bool {
			h.runner.mu.Lock()
			defer h.runner.mu.Unlock()
			return h.runner.loopCtx != nil
		})
		h.runner.Kick("acme/app")
		waitFor(t, func() bool { return h.calls.Load() == 1 })
		for i := 0; i < 10; i++ {
			h.runner.Kick("acme/app") // while it runs
		}
		close(release)
		waitFor(t, func() bool { return h.calls.Load() == 2 })
		time.Sleep(60 * time.Millisecond)
		if n := h.calls.Load(); n != 2 {
			t.Fatalf("kicks during a run made %d runs, want 2", n)
		}
	})
}

func TestKickRunsAtOnceWhateverTheBackstopPace(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.addLauncher("l-builder00001", "acme/app", launcher.RoleBuilder)
	h.loopOnly(t)
	h.runner.Delivered("acme/app")
	h.runner.backstop("acme/app")
	h.idle(t)
	before := h.calls.Load()
	h.runner.Kick("acme/app") // a minute later, long before the backstop is due
	waitFor(t, func() bool { return h.calls.Load() > before })
}
