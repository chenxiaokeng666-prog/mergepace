package store

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/testdb"
)

// #5963: a green status dropped for who posted it is saved per repository
// (any case) by name and account ID, with the login for display; a
// trusted pair is never saved and deletes a saved one; a complete read of
// the same pull request that no longer drops it deletes it; the list
// survives a reload (another connection) and is capped.
func TestNoteDroppedStatuses(t *testing.T) {
	t.Parallel()
	url := testdb.Fresh(t, SchemaKey(), buildTemplate)
	db := openTest(t, url)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 6, 7, 0, 0, 0, time.UTC)
	note := func(repo string, at time.Time, r DroppedRead) {
		t.Helper()
		if err := db.NoteDroppedStatuses(ctx, repo, r, at); err != nil {
			t.Fatal(err)
		}
	}
	list := func(d *DB, repo string) []DroppedStatus {
		t.Helper()
		got, err := d.DroppedStatuses(ctx, repo)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if err := db.NoteDroppedStatuses(ctx, "", DroppedRead{PR: 1}, t0); err == nil {
		t.Fatal("a row naming no repository was saved")
	}
	if err := db.NoteDroppedStatuses(ctx, "acme/app", DroppedRead{}, t0); err == nil {
		t.Fatal("a row naming no pull request was saved")
	}
	ci := DroppedStatus{Name: "ci", Login: "Octo-owner", AccountID: 42}
	deploy := DroppedStatus{Name: "deploy", Login: "octo-owner", AccountID: 42}
	note("Acme/App", t0, DroppedRead{PR: 7, Complete: true,
		Dropped: []DroppedStatus{ci, {Name: "", Login: "x"}, {Name: "lint"}},
		Trusted: []DroppedStatus{deploy}})
	got := list(db, "acme/app")
	if len(got) != 1 || got[0].Name != "ci" || got[0].Login != "Octo-owner" || got[0].AccountID != 42 || got[0].PR != 7 || !got[0].Since.Equal(t0) {
		t.Fatalf("first: %+v", got)
	}

	// A reload (another connection, as a restart or another server copy)
	// reads the same list; the login renamed under the same ID is the same
	// pair and keeps its time.
	again := openTest(t, url)
	if err := again.NoteDroppedStatuses(ctx, "acme/app", DroppedRead{PR: 7, Complete: true,
		Dropped: []DroppedStatus{{Name: "ci", Login: "renamed", AccountID: 42}}}, t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := list(again, "ACME/app"); len(got) != 1 || got[0].Login != "renamed" || !got[0].Since.Equal(t0) {
		t.Fatalf("after a reload: %+v", got)
	}

	// Another pull request reading it counted (that account made no commit
	// there) leaves it; an incomplete read of the same one does too.
	note("acme/app", t0, DroppedRead{PR: 8, Complete: true})
	note("acme/app", t0, DroppedRead{PR: 7})
	if got := list(db, "acme/app"); len(got) != 1 {
		t.Fatalf("kept: %+v", got)
	}
	// A complete read of the same pull request that no longer drops it
	// deletes it.
	note("acme/app", t0, DroppedRead{PR: 7, Complete: true})
	if got := list(db, "acme/app"); len(got) != 0 {
		t.Fatalf("no longer dropped: %+v", got)
	}

	// Trusted on any pull request: deleted.
	note("acme/app", t0, DroppedRead{PR: 7, Dropped: []DroppedStatus{ci}})
	note("acme/app", t0, DroppedRead{PR: 9, Trusted: []DroppedStatus{ci}})
	if got := list(db, "acme/app"); len(got) != 0 {
		t.Fatalf("trusted: %+v", got)
	}
	// Other repositories are their own.
	note("acme/other", t0, DroppedRead{PR: 1, Dropped: []DroppedStatus{ci}})
	if got := list(db, "acme/app"); len(got) != 0 {
		t.Fatalf("another repository's: %+v", got)
	}

	// Capped: the oldest go first.
	for i := 0; i < MaxDroppedPerRepo+3; i++ {
		note("acme/many", t0.Add(time.Duration(i)*time.Minute), DroppedRead{PR: 1,
			Dropped: []DroppedStatus{{Name: fmt.Sprintf("ci-%02d", i), Login: "bot", AccountID: 5}}})
	}
	got = list(db, "acme/many")
	if len(got) != MaxDroppedPerRepo || got[0].Name != fmt.Sprintf("ci-%02d", MaxDroppedPerRepo+2) || got[len(got)-1].Name != "ci-03" {
		t.Fatalf("capped: %d rows, first %+v, last %+v", len(got), got[0], got[len(got)-1])
	}
}
