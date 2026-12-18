package store

import (
	"context"
	"testing"
	"time"
)

// A builder fixing a pull request whose claim was granted saves its silent
// end once, with its words cleaned again (#6617); a start of another rule,
// one that never got its claim, or one already saved changes nothing, and
// every read of the start carries the end.
func TestNoteStartSilentEnd(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	add := func(id, rule string, granted bool) {
		t.Helper()
		addFixStart(t, db, id, rule, now)
		if granted {
			if ok, err := db.NoteStartClaim(ctx, "acme/app", id, "acct:7", "#3", StartClaim{Granted: true}); !ok || err != nil {
				t.Fatalf("grant %s: %v %v", id, ok, err)
			}
		}
	}
	note := func(id, words string) bool {
		t.Helper()
		ok, err := db.NoteStartSilentEnd(ctx, "Acme/App", id, now.Add(time.Hour), words)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	add("s-0001a1", "changes", true)
	add("s-0001b1", "changes", false)
	add("s-0001c1", "conflict", true)
	add("s-0001d1", "ci_failing", true)
	if note("s-0001b1", "x") || note("s-0001c1", "x") {
		t.Fatal("saved for a start without a claim, or of another rule")
	}
	if !note("s-0001a1", "Stopped:\nthe test needs a database. token: mpt_abcdefgh12345678") {
		t.Fatal("first silent end not saved")
	}
	if note("s-0001a1", "again") {
		t.Fatal("saved twice: Mergepace would post twice")
	}
	if !note("s-0001d1", "") {
		t.Fatal("a CI fixer's silent end not saved")
	}
	st, ok, err := db.Start(ctx, "acme/app", "s-0001a1")
	if !ok || err != nil {
		t.Fatalf("read: %v %v", ok, err)
	}
	if !st.SilentEnd.Equal(now.Add(time.Hour)) || st.LastWords != "Stopped: the test needs a database. token: [hidden]" {
		t.Fatalf("saved %v %q", st.SilentEnd, st.LastWords)
	}
	recent, err := db.RecentStarts(ctx, "acme/app", now.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range recent {
		if silent := !s.SilentEnd.IsZero(); silent != (s.ID == "s-0001a1" || s.ID == "s-0001d1") {
			t.Fatalf("%s silent end %v", s.ID, s.SilentEnd)
		}
	}
}
