package main

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/mergepace/mergepace/internal/dispatch"
	"github.com/mergepace/mergepace/internal/launcher"
)

// leaderDispatchDB is a fakeDispatchDB that counts the dispatcher's runs
// that got past its lock (their launcher reads) and the locks let go of.
type leaderDispatchDB struct {
	*fakeDispatchDB
	reads    atomic.Int32
	unlocked atomic.Int32
}

func (d *leaderDispatchDB) RepoLaunchers(ctx context.Context, repo string) ([]launcher.Launcher, error) {
	d.reads.Add(1)
	return d.fakeDispatchDB.RepoLaunchers(ctx, repo)
}

func (d *leaderDispatchDB) TryLockRepo(ctx context.Context, repo string) (dispatch.RepoLock, bool, error) {
	if _, ok, err := d.fakeDispatchDB.TryLockRepo(ctx, repo); err != nil || !ok {
		return nil, ok, err
	}
	return &countedLock{db: d}, true, nil
}

// countedLock is a dispatcher lock that stays held until let go of.
type countedLock struct {
	db   *leaderDispatchDB
	once sync.Once
	gone atomic.Bool
}

func (l *countedLock) Held() bool { return !l.gone.Load() }
func (l *countedLock) Unlock() {
	l.once.Do(func() {
		l.gone.Store(true)
		l.db.unlocked.Add(1)
	})
}

// The dispatcher runs a repository only while this copy leads it (#3953),
// also when it reuses the lock it kept from an earlier run: each run asks
// again (which counts as work for the lead), and once another copy leads
// the repository, or who leads can't be told, the kept lock is let go of
// and the run does nothing.
func TestDispatcherRunsOnlyWhileLeading(t *testing.T) {
	t.Parallel()
	app, _, log := dispatchApp(t, true)
	db := &leaderDispatchDB{fakeDispatchDB: &fakeDispatchDB{lockable: true}}
	k := newDispatcher(app, db, log)
	var leading atomic.Bool
	var asked atomic.Int32
	cs := k.runner.Store.(checkingStore)
	cs.leads = func(_ context.Context, repo string) bool {
		if repo != "acme/app" {
			t.Errorf("leads asked about %q", repo)
		}
		asked.Add(1)
		return leading.Load()
	}
	k.runner.Store = cs
	ctx := context.Background()
	run := func() {
		t.Helper()
		if err := k.runner.Run(ctx, "acme/app"); err != nil {
			t.Fatal(err)
		}
	}

	// Not leading: no lock is asked for and nothing runs.
	run()
	if n := len(db.locks()); n != 0 || db.reads.Load() != 0 {
		t.Fatalf("not leading: %d lock calls, %d runs, want none", n, db.reads.Load())
	}

	// Leading: the first run takes the lock, the second reuses the kept
	// one and still asks whether this copy leads.
	leading.Store(true)
	run()
	run()
	if n := len(db.locks()); n != 1 {
		t.Fatalf("leading: %d lock calls, want 1 (the second run reuses the kept lock)", n)
	}
	if got := db.reads.Load(); got != 2 {
		t.Fatalf("leading: %d runs, want 2", got)
	}
	before := asked.Load()
	if before < 3 {
		t.Fatalf("leads asked %d times, want once per run (the kept lock's run included)", before)
	}

	// Another copy leads now: the kept lock is let go of, no fresh one is
	// taken and the run does nothing.
	leading.Store(false)
	run()
	if got := db.reads.Load(); got != 2 {
		t.Fatalf("after losing the lead: %d runs, want still 2", got)
	}
	if got := db.unlocked.Load(); got != 1 {
		t.Fatalf("kept lock let go of %d times, want 1", got)
	}
	if n := len(db.locks()); n != 1 {
		t.Fatalf("after losing the lead: %d lock calls, want still 1", n)
	}
	if asked.Load() == before {
		t.Fatal("the run with a kept lock didn't ask whether this copy leads")
	}
}
