package store

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// A queued head is saved per repository (any case) and pull request; the
// same head saved again keeps its first time, a new head replaces it, and
// a drop, a move to another head or age forgets it (#4839).
func TestMergeQueued(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	if _, _, ok, err := db.MergeQueued(ctx, "acme/app", 1); ok || err != nil {
		t.Fatalf("nothing saved yet: %v %v", ok, err)
	}
	if err := db.SaveMergeQueued(ctx, "acme/app", 9, "old", t0.Add(-MergeQueuedKeep-time.Hour)); err != nil {
		t.Fatal(err)
	}
	for _, s := range []struct {
		repo string
		pr   int
		head string
		at   time.Time
	}{
		{"Acme/App", 1, "abc", t0},
		{"acme/app", 1, "abc", t0.Add(time.Minute)}, // another copy's add: t0 stays
		{"acme/app", 2, "def", t0},
		{"acme/app", 2, "fed", t0.Add(time.Hour)}, // a new head replaces it
		{"acme/app", 3, "abc123456789ff", t0},
		{"acme/app", 4, "abc123456789ff", t0},
		{"acme/other", 1, "zzz", t0},
	} {
		if err := db.SaveMergeQueued(ctx, s.repo, s.pr, s.head, s.at); err != nil {
			t.Fatal(err)
		}
	}
	check := func(pr int, head string, at time.Time, want bool) {
		t.Helper()
		h, a, ok, err := db.MergeQueued(ctx, "ACME/app", pr)
		if err != nil || ok != want || (want && (h != head || !a.Equal(at))) {
			t.Errorf("#%d: %q %v %v %v, want %q %v %v", pr, h, a, ok, err, head, at, want)
		}
	}
	check(1, "abc", t0, true)
	check(2, "fed", t0.Add(time.Hour), true)
	check(9, "", time.Time{}, false) // older than MergeQueuedKeep: gone

	if err := db.DropMergeQueuedMoved(ctx, "acme/app", 3, "abc123456789"); err != nil {
		t.Fatal(err)
	}
	check(3, "abc123456789ff", t0, true) // the same head: kept
	if err := db.DropMergeQueuedMoved(ctx, "acme/app", 4, "999999999999"); err != nil {
		t.Fatal(err)
	}
	check(4, "", time.Time{}, false)
	if err := db.DropMergeQueued(ctx, "Acme/app", []int{1, 2}); err != nil {
		t.Fatal(err)
	}
	check(1, "", time.Time{}, false)
	check(2, "", time.Time{}, false)
	if _, _, ok, err := db.MergeQueued(ctx, "acme/other", 1); !ok || err != nil {
		t.Fatalf("another repository's head was dropped: %v %v", ok, err)
	}
	if err := db.SaveMergeQueued(ctx, "acme/app", 0, "abc", t0); err == nil {
		t.Fatal("saved a head with no pull request")
	}
}

// A repository keeps only its newest MaxMergeQueued queued heads.
func TestMergeQueuedBounded(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	for i := 1; i <= MaxMergeQueued+2; i++ {
		if err := db.SaveMergeQueued(ctx, "acme/app", i, fmt.Sprint("h", i), t0.Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM merge_queued WHERE repo = 'acme/app'`).Scan(&n); err != nil || n != MaxMergeQueued {
		t.Fatalf("rows %d %v, want %d", n, err, MaxMergeQueued)
	}
	if _, _, ok, _ := db.MergeQueued(ctx, "acme/app", 1); ok {
		t.Fatal("the oldest head was kept")
	}
	if _, _, ok, _ := db.MergeQueued(ctx, "acme/app", MaxMergeQueued+2); !ok {
		t.Fatal("the newest head was dropped")
	}
}
