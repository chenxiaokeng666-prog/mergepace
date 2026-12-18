package store

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/testdb"
)

// #5925: since when a pull request's review state has been unknown is kept
// per repository (any case) and pull request, at its head: the same head
// keeps its time (a restart, another server copy), a new head starts
// again, and a pull request known now or closed is dropped.
func TestNoteUnknown(t *testing.T) {
	t.Parallel()
	url := testdb.Fresh(t, SchemaKey(), buildTemplate)
	db := openTest(t, url)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 5, 18, 55, 0, 0, time.UTC)
	note := func(d *DB, repo string, at time.Time, u ...UnknownPR) map[int]time.Time {
		t.Helper()
		got, err := d.NoteUnknown(ctx, repo, u, at)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if _, err := db.NoteUnknown(ctx, "", nil, t0); err == nil {
		t.Fatal("a row naming no repository was saved")
	}
	got := note(db, "Acme/App", t0, UnknownPR{PR: 12, Head: "a1"}, UnknownPR{PR: 13, Head: "b1"}, UnknownPR{PR: 0, Head: "x"}, UnknownPR{PR: 14})
	if len(got) != 2 || !got[12].Equal(t0) || !got[13].Equal(t0) {
		t.Fatalf("first: %v", got)
	}
	// Ten minutes on, the same heads keep their time.
	t1 := t0.Add(11 * time.Minute)
	if got := note(db, "acme/app", t1, UnknownPR{PR: 12, Head: "a1"}, UnknownPR{PR: 13, Head: "b1"}); !got[12].Equal(t0) || !got[13].Equal(t0) {
		t.Fatalf("again: %v", got)
	}
	// A restart (a new connection, as another server copy) keeps them.
	again := openTest(t, url)
	if got := note(again, "acme/app", t1, UnknownPR{PR: 12, Head: "a1"}, UnknownPR{PR: 13, Head: "b1"}); !got[12].Equal(t0) || !got[13].Equal(t0) {
		t.Fatalf("after a restart: %v", got)
	}
	// #12's head changed: it starts again. #13 is known now: dropped.
	got = note(db, "acme/app", t1, UnknownPR{PR: 12, Head: "a2"})
	if len(got) != 1 || !got[12].Equal(t1) {
		t.Fatalf("head changed: %v", got)
	}
	if got := note(db, "acme/app", t1.Add(time.Minute), UnknownPR{PR: 13, Head: "b1"}); !got[13].Equal(t1.Add(time.Minute)) {
		t.Fatalf("a pull request unknown again starts again: %v", got)
	}
	// Another repository is its own.
	if got := note(db, "acme/other", t1, UnknownPR{PR: 13, Head: "b1"}); !got[13].Equal(t1) {
		t.Fatalf("other repository: %v", got)
	}
	// Nothing unknown: every row of the repository goes.
	if got := note(db, "acme/app", t1); len(got) != 0 {
		t.Fatalf("none unknown: %v", got)
	}
	if got := note(db, "acme/other", t1, UnknownPR{PR: 13, Head: "b1"}); !got[13].Equal(t1) {
		t.Fatalf("other repository lost its row: %v", got)
	}
	// Bounded: at most MaxUnknownPerRepo are saved.
	var many []UnknownPR
	for i := 1; i <= MaxUnknownPerRepo+5; i++ {
		many = append(many, UnknownPR{PR: i, Head: "h"})
	}
	if got := note(db, "acme/app", t1, many...); len(got) != MaxUnknownPerRepo || !got[MaxUnknownPerRepo].Equal(t1) {
		t.Fatalf("cap: %d saved", len(got))
	}
}
