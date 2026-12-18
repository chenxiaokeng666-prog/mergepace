package store

import (
	"context"
	"testing"
	"time"
)

// A hold counts from its first start across runs, restarts and server
// copies (they share the database); one that ended starts again, and so
// does one no run saw for HoldForgetAfter (#1457).
func TestKeepHolds(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC)
	keep := func(repo string, at time.Time, reasons ...string) map[string]time.Time {
		t.Helper()
		got, err := db.KeepHolds(ctx, repo, reasons, at)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	a, b := "1 reviewer at work: #8 waits.", "The hourly limit is reached."
	got := keep("Acme/App", t0, a)
	if !got[a].Equal(t0) || len(got) != 1 {
		t.Fatalf("first run: %v", got)
	}
	// A later run (any copy, the repository's name in any case) keeps a's
	// start and starts b.
	got = keep("acme/app", t0.Add(time.Minute), a, b)
	if !got[a].Equal(t0) || !got[b].Equal(t0.Add(time.Minute)) {
		t.Fatalf("second run: %v", got)
	}
	// Another repository's holds are its own.
	if got := keep("acme/other", t0.Add(time.Minute), a); !got[a].Equal(t0.Add(time.Minute)) {
		t.Fatalf("other repository: %v", got)
	}
	// a ended: its row goes, and it starts again when it comes back.
	keep("acme/app", t0.Add(2*time.Minute), b)
	got = keep("acme/app", t0.Add(3*time.Minute), a, b)
	if !got[a].Equal(t0.Add(3*time.Minute)) || !got[b].Equal(t0.Add(time.Minute)) {
		t.Fatalf("after a ended: %v", got)
	}
	// No holds clears the repository.
	if got := keep("acme/app", t0.Add(4*time.Minute)); len(got) != 0 {
		t.Fatalf("no holds: %v", got)
	}
	var n int
	if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM dispatch_holds WHERE repo = 'acme/app'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("rows left: %d, %v", n, err)
	}
	// A hold no run saw for HoldForgetAfter starts again; its old row is
	// cleaned.
	late := t0.Add(time.Minute + HoldForgetAfter + time.Second)
	db.cleanHolds(ctx, late)
	if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM dispatch_holds`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("old rows left: %d, %v", n, err)
	}
	keep("acme/other", t0.Add(2*time.Minute), a)
	if got := keep("acme/other", late.Add(time.Minute), a); !got[a].Equal(late.Add(time.Minute)) {
		t.Fatalf("after a gap: %v", got)
	}
}

// The clean-up runs in the background and one at a time, so a run (which
// holds its repository's lock) never waits for it.
func TestCleanHoldsSoon(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC)
	if _, err := db.KeepHolds(ctx, "acme/old", []string{"x"}, t0); err != nil {
		t.Fatal(err)
	}
	// KeepHolds starts the clean-up itself about one call in 100: let that
	// one end first, so the test's own start below isn't refused (#1767).
	db.holdsClean.wg.Wait()
	late := t0.Add(HoldForgetAfter + time.Second)
	// One is already running: nothing more starts.
	if !db.holdsClean.start() {
		t.Fatal("couldn't mark a clean-up running")
	}
	db.cleanHoldsSoon(ctx, late)
	db.holdsClean.done()
	db.holdsClean.wg.Wait()
	count := func() int {
		var n int
		if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM dispatch_holds`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(); n != 1 {
		t.Fatalf("a second clean-up ran: %d rows, want 1", n)
	}
	db.cleanHoldsSoon(ctx, late)
	db.holdsClean.wg.Wait()
	if n := count(); n != 0 {
		t.Fatalf("%d old rows left, want 0", n)
	}
	db.holdsClean.mu.Lock()
	running := db.holdsClean.running
	db.holdsClean.mu.Unlock()
	if running {
		t.Fatal("the clean-up didn't end")
	}
}

// #1601 item 4: Close waits for a clean-up still running before it closes
// the pool, and none starts after.
func TestCloseWaitsForCleanHolds(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC)
	if _, err := db.KeepHolds(ctx, "acme/old", []string{"x"}, t0); err != nil {
		t.Fatal(err)
	}
	db.cleanHoldsSoon(ctx, t0.Add(HoldForgetAfter+time.Second))
	db.Close()
	db.holdsClean.mu.Lock()
	running := db.holdsClean.running
	db.holdsClean.mu.Unlock()
	if running {
		t.Fatal("Close returned while the clean-up ran")
	}
	if db.holdsClean.start() {
		t.Fatal("a clean-up started after Close")
	}
}
