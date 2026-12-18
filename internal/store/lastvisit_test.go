package store

import (
	"context"
	"testing"
	"time"
)

// A person's last visit is kept per person and repository (any case): the
// first visit has none, a reload within the gap keeps the same one, a load
// past the gap moves it to the previous load, an older clock moves nothing,
// and a visit not seen for LastVisitKeep is gone (#3273).
func TestLastVisit(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 22, 9, 0, 0, 0, time.UTC)
	gap := 30 * time.Minute
	visit := func(repo string, person int64, at time.Time) time.Time {
		t.Helper()
		since, err := db.LastVisit(ctx, repo, person, at, gap)
		if err != nil {
			t.Fatal(err)
		}
		return since
	}

	if _, err := db.LastVisit(ctx, "", 1, t0, gap); err == nil {
		t.Fatal("kept a visit naming no repository")
	}
	if _, err := db.LastVisit(ctx, "acme/app", 0, t0, gap); err == nil {
		t.Fatal("kept a visit naming no person")
	}

	if s := visit("Acme/App", 1, t0); !s.IsZero() {
		t.Fatalf("first visit: since %v, want none", s)
	}
	if s := visit("acme/app", 1, t0.Add(10*time.Minute)); !s.IsZero() {
		t.Fatalf("reload within the gap: since %v, want none still", s)
	}
	// Another person and another repository have visits of their own.
	if s := visit("acme/app", 2, t0.Add(time.Hour)); !s.IsZero() {
		t.Fatalf("another person's first visit: since %v", s)
	}
	if s := visit("acme/other", 1, t0.Add(time.Hour)); !s.IsZero() {
		t.Fatalf("another repository's first visit: since %v", s)
	}

	// Past the gap after the latest load (t0+10m): a new visit.
	t1 := t0.Add(2 * time.Hour)
	if s := visit("ACME/app", 1, t1); !s.Equal(t0.Add(10 * time.Minute)) {
		t.Fatalf("new visit: since %v, want %v", s, t0.Add(10*time.Minute))
	}
	if s := visit("acme/app", 1, t1.Add(5*time.Minute)); !s.Equal(t0.Add(10 * time.Minute)) {
		t.Fatalf("reload of the new visit: since %v", s)
	}
	// Another copy's slower clock moves nothing.
	if s := visit("acme/app", 1, t0); !s.Equal(t0.Add(10 * time.Minute)) {
		t.Fatalf("older clock: since %v", s)
	}
	t2 := t1.Add(24 * time.Hour)
	if s := visit("acme/app", 1, t2); !s.Equal(t1.Add(5 * time.Minute)) {
		t.Fatalf("next day: since %v, want %v", s, t1.Add(5*time.Minute))
	}

	// Not seen for LastVisitKeep: deleted, so the next one is a first visit.
	if s := visit("acme/app", 1, t2.Add(LastVisitKeep+time.Minute)); !s.IsZero() {
		t.Fatalf("after %v away: since %v, want none", LastVisitKeep, s)
	}
	var n int
	if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM last_visits`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("%d visits kept, want only the latest one", n)
	}
}
