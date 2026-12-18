package dispatch

import (
	"context"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/launcher"
)

func TestRunDoesNothingWhileTheLockIsHeld(t *testing.T) {
	h := newHarness(t)
	h.addLauncher("l-builder00001", "acme/app", launcher.RoleBuilder)
	h.freeTask()
	lock, ok, _ := h.store.TryLockRepo(context.Background(), "Acme/App")
	if !ok {
		t.Fatal("couldn't take the lock")
	}
	h.run()
	if len(h.kind.Calls()) != 0 || h.calls.Load() != 0 || len(h.store.made(0)) != 0 {
		t.Fatal("a run went ahead while another held the lock")
	}
	lock.Unlock()
	h.run()
	if len(h.kind.Calls()) != 1 {
		t.Fatal("no start once the lock was free")
	}
	if !h.store.locked["acme/app"] {
		t.Fatal("the run let go of the lock: an active repository's runs should stay on this copy")
	}
	h.runner.releaseKept(true)
	if h.store.locked["acme/app"] {
		t.Fatal("the lock wasn't let go when asked")
	}
}

// A kept lock that the database let go while the copy idled (its
// connection died unseen) is not reused: the next run takes the lock afresh.
func TestRunTakesTheLockAfreshWhenTheKeptOneWasLost(t *testing.T) {
	h := newHarness(t)
	h.addLauncher("l-builder00001", "acme/app", launcher.RoleBuilder)
	h.freeTask()
	h.run()
	if !h.store.locked["acme/app"] {
		t.Fatal("the lock wasn't kept")
	}
	calls := h.store.lockCalls
	h.run()
	if h.store.lockCalls != calls {
		t.Fatal("a live kept lock wasn't reused")
	}
	h.store.mu.Lock()
	h.store.silent = true
	h.store.mu.Unlock()
	h.run()
	if h.store.lockCalls != calls+1 {
		t.Fatal("a kept lock the database let go was reused instead of taken afresh")
	}
}

// Two copies share one database: the copy that ran a repository keeps it
// while it is active; when it stops, the other takes over.
func TestRunStaysOnTheCopyThatRanTheRepository(t *testing.T) {
	a := newHarness(t)
	a.addLauncher("l-builder00001", "acme/app", launcher.RoleBuilder)
	a.freeTask()
	b := newHarness(t)
	b.store = a.store
	b.runner.Store = a.store
	b.runner.Now = a.clock.Now

	a.run() // takes the repository
	b.run()
	if b.calls.Load() != 0 {
		t.Fatal("the second copy ran a repository the first copy keeps")
	}
	a.run()
	if a.calls.Load() < 2 {
		t.Fatal("the first copy didn't run its repository again")
	}

	// Quiet for KeepLockFor: the lock is let go, and the other copy may run it.
	a.clock.Add(KeepLockFor)
	a.runner.releaseKept(false)
	b.run()
	if b.calls.Load() == 0 {
		t.Fatal("the second copy didn't take the repository over after the first went quiet")
	}
	// Stopping the first copy lets go at once.
	b.runner.releaseKept(true)
	a.run()
	a.runner.releaseKept(true)
	if a.store.locked["acme/app"] {
		t.Fatal("a stopped copy kept the lock")
	}
}

// #373: a run checks its lock before each start it records, and stops once
// the lock is lost (its connection broke, so another run may hold it).
func TestRunStopsWhenTheLockIsLost(t *testing.T) {
	h := newHarness(t)
	h.addLauncher("l-builder00001", "acme/app", launcher.RoleBuilder)
	h.freeTask()
	h.store.lost = true
	h.run()
	if made := h.store.made(0); len(made) != 0 || len(h.kind.Calls()) != 0 {
		t.Fatalf("started after the lock was lost: %+v", made)
	}
	if !strings.Contains(h.logs.String(), "lock was lost") {
		t.Fatalf("no line about the lost lock:\n%s", h.logs.String())
	}
	h.store.lost = false
	h.run()
	if made := h.store.made(0); len(made) != 1 {
		t.Fatalf("starts with the lock kept: %+v", made)
	}
}
