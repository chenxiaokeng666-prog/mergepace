package setupcheck

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

// postedHost is fakeHost noting the CanPostCheck its Read was given.
type postedHost struct {
	*fakeHost
	given Check
}

func (h *postedHost) Read(ctx context.Context, repo string, f *Facts) error {
	h.given = f.CanPostCheck
	return h.fakeHost.Read(ctx, repo, f)
}

// A note is saved only when it says something new (or its same value is
// noteAgain old), so a check posted on every push costs no write; another
// server copy reads it, without taking it for a check, and the copy that
// checks gives it to the host's read.
func TestNoteIsSharedAndSavedOnlyWhenNew(t *testing.T) {
	now := runAt
	clock := func() time.Time { return now }
	db := &fakeSaved{m: map[string]Result{}}
	h := &postedHost{fakeHost: &fakeHost{repos: []string{"acme/a"}}}
	a := &Runner{Host: h, Settings: fakeSettings{}, Saved: db, Now: clock}
	b := &Runner{Host: h, Settings: fakeSettings{}, Saved: db, Now: clock}
	ctx := context.Background()

	if n := b.Noted("acme/a"); n.Posted() != NotRead || n != (Noted{}) {
		t.Fatalf("nothing noted yet: %+v", n)
	}
	a.Note(ctx, "acme/a", Noted{CheckPosted: Yes, CheckPostedAt: now})
	a.Note(ctx, "Acme/A", Noted{CheckPosted: Yes, CheckPostedAt: now.Add(time.Minute)})
	if db.saves != 1 {
		t.Fatalf("the same note saved %d times, want once", db.saves)
	}
	a.Note(ctx, "acme/a", Noted{CheckPosted: Yes, CheckPostedAt: now.Add(noteAgain)})
	a.Note(ctx, "acme/a", Noted{CheckPosted: No, CheckPostedAt: now.Add(noteAgain + time.Second)})
	if db.saves != 3 {
		t.Fatalf("saves %d, want 3 (again after noteAgain, then the change)", db.saves)
	}
	if _, _, ok := a.Latest("acme/a"); ok {
		t.Fatal("a note alone shows as a check")
	}
	now = now.Add(savedFresh) // B read "nothing" just now: it reads again after savedFresh
	if got := b.Noted("ACME/a").Posted(); got != No {
		t.Fatalf("copy B reads %v, want No", got)
	}
	if _, _, ok := b.Latest("acme/a"); ok {
		t.Fatal("copy B shows a note alone as a check")
	}
	// The checking copy gives the note to the host's read, and keeps it
	// with the rows it saves.
	if _, err := b.Refresh(ctx, "acme/a"); err != nil {
		t.Fatal(err)
	}
	if h.given != No {
		t.Fatalf("the host's read was given %v, want No", h.given)
	}
	if got := db.m["acme/a"]; got.Checked.IsZero() || got.Noted.Posted() != No {
		t.Fatalf("saved after the check: %+v", got)
	}
	now = now.Add(savedFresh)
	if _, _, ok := a.Latest("acme/a"); !ok || a.Noted("acme/a").Posted() != No {
		t.Fatal("copy A lost the note when it read the check")
	}
}

// Of two notes of one fact the newer wins; the first run keeps the
// earliest time it was seen done; facts not noted are left.
func TestNotedMerge(t *testing.T) {
	t0 := runAt
	n := Noted{CheckPosted: Yes, CheckPostedAt: t0, IssueRefused: IssueNotAllowed, IssueAt: t0, FirstRunDone: t0}
	got := n.Merge(Noted{CheckPosted: No, CheckPostedAt: t0.Add(-time.Minute), IssueAt: t0.Add(time.Minute), FirstRunDone: t0.Add(time.Hour)})
	want := Noted{CheckPosted: Yes, CheckPostedAt: t0, IssueRefused: "", IssueAt: t0.Add(time.Minute), FirstRunDone: t0}
	if got != want {
		t.Fatalf("merge: %+v, want %+v", got, want)
	}
	if got := n.Merge(Noted{}); got != n {
		t.Fatalf("an empty note changed %+v into %+v", n, got)
	}
}

// A repository this copy knows is uninstalled isn't noted; the first run
// done is saved once.
func TestNoteSkipsUninstalledAndFirstRunOnce(t *testing.T) {
	db := &fakeSaved{m: map[string]Result{}}
	r := &Runner{Host: &fakeHost{repos: []string{"acme/a"}}, Saved: db, Now: func() time.Time { return runAt }}
	r.keepOnly([]string{"acme/a"})
	ctx := context.Background()
	r.Note(ctx, "acme/gone", Noted{FirstRunDone: runAt})
	r.Note(ctx, "acme/a", Noted{FirstRunDone: runAt})
	r.Note(ctx, "acme/a", Noted{FirstRunDone: runAt.Add(noteAgain * 10)})
	if db.saves != 1 || !db.m["acme/a"].Noted.FirstRunDone.Equal(runAt) {
		t.Fatalf("saves %d, saved %+v", db.saves, db.m)
	}
	if !r.Noted("acme/gone").FirstRunDone.IsZero() {
		t.Fatal("an uninstalled repository was noted")
	}
}

// A note Saved refused isn't lost: the next Note saves it, even of the
// same fact (memory already has it), and so does the next check.
func TestNoteSavedAgainAfterFailure(t *testing.T) {
	now := runAt
	clock := func() time.Time { return now }
	db := &fakeSaved{m: map[string]Result{}, fail: errors.New("database not open yet")}
	h := &fakeHost{repos: []string{"acme/a", "acme/b"}}
	r := &Runner{Host: h, Settings: fakeSettings{}, Saved: db, Now: clock}
	ctx := context.Background()

	r.Note(ctx, "acme/a", Noted{FirstRunDone: now})
	r.Note(ctx, "acme/b", Noted{FirstRunDone: now})
	if db.saves != 0 {
		t.Fatalf("saved %d with the database refusing", db.saves)
	}
	db.mu.Lock()
	db.fail = nil
	db.mu.Unlock()
	// The same fact noted again: memory has it, but it was never saved.
	r.Note(ctx, "acme/a", Noted{FirstRunDone: now.Add(time.Minute)})
	if got := db.m["acme/a"].Noted.FirstRunDone; !got.Equal(now) {
		t.Fatalf("acme/a saved first run done %v, want %v", got, now)
	}
	// Nothing noted for acme/b since: its next check saves it.
	if _, err := r.Refresh(ctx, "acme/b"); err != nil {
		t.Fatal(err)
	}
	if got := db.m["acme/b"]; got.Checked.IsZero() || !got.Noted.FirstRunDone.Equal(now) {
		t.Fatalf("acme/b after its check: %+v", got)
	}
	saves := db.saves
	r.Note(ctx, "acme/b", Noted{FirstRunDone: now.Add(time.Hour)})
	if db.saves != saves {
		t.Fatal("saved again once it was saved")
	}
}

// A newer NotRead with a time (nothing notes one today) reads as never
// noted, so the host's own read stands.
func TestNotReadNoteGivesHostsRead(t *testing.T) {
	now := runAt
	h := &postedHost{fakeHost: &fakeHost{repos: []string{"acme/a"}}}
	r := &Runner{Host: h, Settings: fakeSettings{}, Now: func() time.Time { return now }}
	ctx := context.Background()
	r.Note(ctx, "acme/a", Noted{CheckPosted: No, CheckPostedAt: now})
	r.Note(ctx, "acme/a", Noted{CheckPosted: NotRead, CheckPostedAt: now.Add(time.Minute)})
	if got := r.Noted("acme/a").Posted(); got != NotRead {
		t.Fatalf("after a newer NotRead: %v, want NotRead", got)
	}
	if _, err := r.Refresh(ctx, "acme/a"); err != nil {
		t.Fatal(err)
	}
	if h.given != NotRead {
		t.Fatalf("the host's read was given %v, want NotRead (its own read stands)", h.given)
	}
}

// A copy whose memory is out of date compares a note with what is saved:
// copy A remembers No, copy B saved Yes since, A is refused again: A
// saves No at once instead of leaving Yes in the database for up to
// noteAgain (fail closed).
func TestNoteComparesWithSaved(t *testing.T) {
	now := runAt
	clock := func() time.Time { return now }
	db := &fakeSaved{m: map[string]Result{}}
	h := &fakeHost{repos: []string{"acme/a"}}
	a := &Runner{Host: h, Settings: fakeSettings{}, Saved: db, Now: clock}
	b := &Runner{Host: h, Settings: fakeSettings{}, Saved: db, Now: clock}
	ctx := context.Background()

	a.Note(ctx, "acme/a", Noted{CheckPosted: No, CheckPostedAt: now})
	now = now.Add(time.Minute)
	b.Note(ctx, "acme/a", Noted{CheckPosted: Yes, CheckPostedAt: now})
	if got := db.m["acme/a"].Noted.Posted(); got != Yes {
		t.Fatalf("saved %v after B's post, want Yes", got)
	}
	now = now.Add(time.Minute)
	a.Note(ctx, "acme/a", Noted{CheckPosted: No, CheckPostedAt: now})
	if got := db.m["acme/a"].Noted.Posted(); got != No {
		t.Fatalf("saved %v after A was refused again, want No", got)
	}
	// Read just now: the same note again within savedFresh reads nothing.
	reads, saves := db.reads, db.saves
	a.Note(ctx, "acme/a", Noted{CheckPosted: No, CheckPostedAt: now.Add(time.Second)})
	if db.reads != reads || db.saves != saves {
		t.Fatalf("reads %d→%d, saves %d→%d: want none within savedFresh", reads, db.reads, saves, db.saves)
	}
}

// A refused re-run of main's failed jobs is noted like the status issue's
// refusal: the newer note wins, the same value isn't saved again until
// noteAgain has passed, a change is saved at once, and another copy reads
// it.
func TestNoteRerunRefused(t *testing.T) {
	now := runAt
	clock := func() time.Time { return now }
	db := &fakeSaved{m: map[string]Result{}}
	h := &fakeHost{repos: []string{"acme/a"}}
	a := &Runner{Host: h, Settings: fakeSettings{}, Saved: db, Now: clock}
	b := &Runner{Host: h, Settings: fakeSettings{}, Saved: db, Now: clock}
	ctx := context.Background()

	a.Note(ctx, "acme/a", Noted{RerunRefused: true, RerunAt: now})
	a.Note(ctx, "acme/a", Noted{RerunRefused: true, RerunAt: now.Add(time.Minute)})
	if db.saves != 1 {
		t.Fatalf("the same refusal saved %d times, want once", db.saves)
	}
	if n := b.Noted("acme/a"); !n.RerunRefused || !n.RerunAt.Equal(now) {
		t.Fatalf("copy B reads %+v, want the refusal", n)
	}
	a.Note(ctx, "acme/a", Noted{RerunRefused: false, RerunAt: now.Add(2 * time.Minute)})
	if db.saves != 2 {
		t.Fatalf("saves %d, want 2 (an accepted re-run is saved at once)", db.saves)
	}
	now = now.Add(savedFresh)
	if n := b.Noted("acme/a"); n.RerunRefused {
		t.Fatalf("copy B still reads the refusal after an accepted re-run: %+v", n)
	}

	// Merge: the newer note wins, either way.
	t0 := runAt
	refused := Noted{RerunRefused: true, RerunAt: t0}
	if got := refused.Merge(Noted{RerunAt: t0.Add(-time.Minute)}); got != refused {
		t.Fatalf("an older accepted re-run won: %+v", got)
	}
	if got := refused.Merge(Noted{RerunAt: t0.Add(time.Minute)}); got.RerunRefused || !got.RerunAt.Equal(t0.Add(time.Minute)) {
		t.Fatalf("a newer accepted re-run lost: %+v", got)
	}
	if (Noted{RerunAt: t0}).empty() {
		t.Fatal("a noted re-run counts as empty, so a failed save would lose it")
	}
}

func TestListedUnder(t *testing.T) {
	t.Parallel()
	r := &Runner{}
	if got := r.ListedUnder("acme"); len(got) != 0 {
		t.Fatalf("before a listing: %v", got)
	}
	r.keepOnly([]string{"Acme/app", "acme/other", "acmecorp/x", "zed/y"})
	got := r.ListedUnder("ACME")
	slices.Sort(got)
	if want := []string{"acme/app", "acme/other"}; !slices.Equal(got, want) {
		t.Errorf("ListedUnder = %v, want %v", got, want)
	}
}
