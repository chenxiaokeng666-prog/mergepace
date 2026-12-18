package github

import (
	"context"
	"errors"
	"testing"
	"time"
)

// #4915: in requests mode the drops job (DropsDue) takes RunDrops's place:
// a repository ID dropped on one copy is dropped on another sharing the
// database once the job runs there; the job is next due at RunDrops's
// pace, deletes old drops about every dropPruneEvery, and returns a
// failing read (the kept ID is then trusted only as RunDrops leaves it).
func TestRepoIDsDropsDue(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	f := &fakeIDs{ids: map[string]string{"acme/app": "1"}}
	shared := &fakeDrops{}
	a := &RepoIDs{Fetch: f.fetch, Now: clock, Shared: shared}
	b := &RepoIDs{Fetch: f.fetch, Now: clock, Shared: shared}
	ctx := context.Background()
	for _, r := range []*RepoIDs{a, b} {
		if id, err := r.Current(ctx, "acme/app"); err != nil || id != "1" {
			t.Fatalf("Current = %q, %v; want 1", id, err)
		}
	}
	next, err := b.DropsDue(ctx, "", now)
	if err != nil || !next.Equal(now.Add(DropSyncEvery)) {
		t.Fatalf("DropsDue = %v, %v; want %v, nil", next, err, now.Add(DropSyncEvery))
	}
	if id, err := b.Cached("acme/app"); err != nil || id != "1" {
		t.Fatalf("before the drop: %q, %v; want 1 kept", id, err)
	}

	// Replaced under the same name; the webhook reaches copy a.
	f.set("acme/app", "2", false)
	if err := a.Drop(ctx, []string{"acme/app"}, []string{"1"}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Second)
	if id, err := b.Cached("acme/app"); err != nil || id != "1" {
		t.Fatalf("before b's job ran: %q, %v; want the old ID still kept", id, err)
	}
	if _, err := b.DropsDue(ctx, "", now); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Cached("acme/app"); !errors.Is(err, ErrIDUnknown) {
		t.Fatalf("copy b after the job: %v, want ErrIDUnknown (old ID dropped)", err)
	}
	if id, err := b.Current(ctx, "acme/app"); err != nil || id != "2" {
		t.Fatalf("copy b reads again: %q, %v; want 2", id, err)
	}

	// Old drops are deleted within dropPruneEvery of the first run (half
	// as much again if one of the runs above deleted them), then about
	// every dropPruneEvery.
	first := now
	pruned := func() time.Time {
		shared.mu.Lock()
		defer shared.mu.Unlock()
		at := shared.pruned
		shared.pruned = time.Time{}
		return at
	}
	pruned() // (a delete in the runs above, if their time came)
	var at, cut time.Time
	for i := 0; i < 3 && cut.IsZero(); i++ {
		now = now.Add(dropPruneEvery / 2)
		if _, err := b.DropsDue(ctx, "", now); err != nil {
			t.Fatal(err)
		}
		at, cut = now, pruned()
	}
	if cut.IsZero() || at.Sub(first) > dropPruneEvery*3/2 || !cut.Equal(at.Add(-RepoIDTTL-DropLookback)) {
		t.Fatalf("old drops deleted before %v at %v, want within %v of the first run (%v)", cut, at, dropPruneEvery, first)
	}
	if _, err := b.DropsDue(ctx, "", at.Add(dropPruneEvery/2-time.Second)); err != nil {
		t.Fatal(err)
	}
	if again := pruned(); !again.IsZero() {
		t.Fatalf("deleted again before half of %v: %v", dropPruneEvery, again)
	}

	// The database goes down: the job says so, and the kept ID is trusted
	// only for DropSyncedFor after the last read that worked.
	shared.setDown(true)
	if _, err := b.DropsDue(ctx, "", now); err == nil {
		t.Fatal("DropsDue with the database down: no error, want one")
	}
	now = now.Add(UnsharedTTL)
	if _, err := b.Cached("acme/app"); !errors.Is(err, ErrIDUnknown) {
		t.Fatalf("job failing past UnsharedTTL: %v, want ErrIDUnknown", err)
	}

	// Without Shared: nothing to read, never due.
	solo := &RepoIDs{Fetch: f.fetch, Now: clock}
	if next, err := solo.DropsDue(ctx, "", now); err != nil || !next.IsZero() {
		t.Fatalf("DropsDue without Shared = %v, %v; want zero, nil", next, err)
	}
}
