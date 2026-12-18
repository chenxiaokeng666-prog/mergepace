package store

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// A merge hold is kept per repository (any case) and read by every copy
// until it expires; a newer hold is never replaced by an older one, and a
// hold on every repository holds each (#3378).
func TestMergeHolds(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	read := func(repo string, expired time.Time) time.Time {
		t.Helper()
		at, err := db.MergeHold(ctx, repo, expired)
		if err != nil {
			t.Fatal(err)
		}
		return at
	}
	if at := read("acme/app", t0.Add(-time.Hour)); !at.IsZero() {
		t.Fatalf("nothing held yet: %v", at)
	}
	if err := db.NoteMergeHold(ctx, "", t0, t0.Add(-time.Hour)); err == nil {
		t.Fatal("a hold naming no repository was saved")
	}
	if err := db.NoteMergeHold(ctx, "Acme/App", t0, t0.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if at := read("acme/APP", t0.Add(-time.Hour)); !at.Equal(t0) {
		t.Fatalf("held: %v, want %v", at, t0)
	}
	if at := read("acme/other", t0.Add(-time.Hour)); !at.IsZero() {
		t.Fatalf("another repository is held: %v", at)
	}
	// An older drop saved later (another copy's clock) keeps the newer.
	if err := db.NoteMergeHold(ctx, "acme/app", t0.Add(-time.Minute), t0.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if at := read("acme/app", t0.Add(-time.Hour)); !at.Equal(t0) {
		t.Fatalf("an older drop replaced the newer: %v", at)
	}
	// Expired: not read, and deleted by the next save.
	if at := read("acme/app", t0); !at.IsZero() {
		t.Fatalf("an expired hold is read: %v", at)
	}
	if err := db.NoteMergeHold(ctx, "acme/next", t0.Add(time.Hour), t0); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM merge_holds WHERE repo_key = 'acme/app'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("expired rows left: %d %v", n, err)
	}
	// A hold on every repository holds each, the newer of the two counting.
	if err := db.NoteMergeHold(ctx, MergeHoldAll, t0.Add(2*time.Hour), t0); err != nil {
		t.Fatal(err)
	}
	if at := read("acme/quiet", t0); !at.Equal(t0.Add(2 * time.Hour)) {
		t.Fatalf("hold on all: %v", at)
	}
	if at := read("acme/next", t0); !at.Equal(t0.Add(2 * time.Hour)) {
		t.Fatalf("hold on all beside its own: %v", at)
	}
}

// Once MaxMergeHolds repositories are held, a hold on another holds every
// repository rather than forget one; a repository held already is updated
// in place.
func TestMergeHoldsBounded(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	if _, err := db.pool.Exec(ctx, `INSERT INTO merge_holds (repo_key, held_at)
		SELECT 'o/r' || i, $1 FROM generate_series(1, $2) AS i`, t0, MaxMergeHolds); err != nil {
		t.Fatal(err)
	}
	if err := db.NoteMergeHold(ctx, "o/r1", t0.Add(time.Minute), t0.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if at, err := db.MergeHold(ctx, "acme/quiet", t0.Add(-time.Hour)); err != nil || !at.IsZero() {
		t.Fatalf("updating a held repository held all: %v %v", at, err)
	}
	if err := db.NoteMergeHold(ctx, "acme/new", t0.Add(2*time.Minute), t0.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	for _, repo := range []string{"acme/new", "acme/quiet", fmt.Sprintf("o/r%d", MaxMergeHolds)} {
		if at, err := db.MergeHold(ctx, repo, t0.Add(-time.Hour)); err != nil || !at.Equal(t0.Add(2*time.Minute)) {
			t.Fatalf("%s past the bound: %v %v", repo, at, err)
		}
	}
}
