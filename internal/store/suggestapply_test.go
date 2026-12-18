package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
)

// A held suggestion keeps the time it first held across ticks (and across
// a restart: it is read from the database), a tick it doesn't hold on
// drops it, and another repository's rows are left alone (#4933).
func TestSuggestionTicks(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	file := SuggestionKey{Rule: "file_clash", Target: "go.mod"}
	task := SuggestionKey{Rule: "waits_on_task", Target: "#12"}
	got, err := db.SaveSuggestionTicks(ctx, "Acme/App", []SuggestionKey{file, task}, t0)
	if err != nil {
		t.Fatal(err)
	}
	if s := got[file]; !s.HeldSince.Equal(t0) || !s.LastSeen.Equal(t0) || s.Applied || len(got) != 2 {
		t.Fatalf("first tick: %+v", got)
	}
	if _, err := db.SaveSuggestionTicks(ctx, "acme/other", []SuggestionKey{file}, t0); err != nil {
		t.Fatal(err)
	}
	// 15 minutes on, only the file still holds: the task's row goes.
	got, err = db.SaveSuggestionTicks(ctx, "acme/app", []SuggestionKey{file}, t0.Add(15*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if s := got[file]; !s.HeldSince.Equal(t0) || !s.LastSeen.Equal(t0.Add(15*time.Minute)) || len(got) != 1 {
		t.Fatalf("second tick: %+v", got)
	}
	// The task holds again: it starts over. A clock behind keeps last_seen.
	got, err = db.SaveSuggestionTicks(ctx, "acme/app", []SuggestionKey{file, task}, t0.Add(10*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if s := got[task]; !s.HeldSince.Equal(t0.Add(10 * time.Minute)) {
		t.Fatalf("task again: %+v", s)
	}
	if s := got[file]; !s.LastSeen.Equal(t0.Add(15 * time.Minute)) {
		t.Fatalf("clock behind: %+v", s)
	}
	// Nothing holds: every row of the repository goes; the other stays.
	if got, err = db.SaveSuggestionTicks(ctx, "acme/app", nil, t0.Add(30*time.Minute)); err != nil || len(got) != 0 {
		t.Fatalf("none: %v %v", got, err)
	}
	if got, err = db.SaveSuggestionTicks(ctx, "acme/other", []SuggestionKey{file}, t0.Add(30*time.Minute)); err != nil || !got[file].HeldSince.Equal(t0) {
		t.Fatalf("other repository: %v %v", got, err)
	}
	// Rows of a repository not refreshed for a month are deleted.
	if n, err := db.DeleteOldSuggestionTicks(ctx, t0.Add(30*time.Minute+SuggestionTicksKeep+time.Minute)); err != nil || n != 1 {
		t.Fatalf("delete old: %d %v", n, err)
	}
}

// A change is claimed once per repository, rule and target: a second copy's
// claim is refused while the first holds it and after it is made, a claim
// dropped can be taken again, and one left unfinished is taken over after
// SuggestionClaimFor (#4933).
func TestSuggestionClaims(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	key := SuggestionKey{Rule: "file_clash", Target: "go.mod"}
	id, ok, err := db.ClaimSuggestion(ctx, "Acme/App", key, "routing.one_at_a_time", t0)
	if err != nil || !ok {
		t.Fatalf("first claim: %v %v", ok, err)
	}
	if _, ok, err := db.ClaimSuggestion(ctx, "acme/app", key, "routing.one_at_a_time", t0.Add(time.Minute)); err != nil || ok {
		t.Fatalf("second copy while held: %v %v", ok, err)
	}
	if got, err := db.SaveSuggestionTicks(ctx, "acme/app", []SuggestionKey{key}, t0); err != nil || !got[key].Applied {
		t.Fatalf("a claimed change counts as applied: %v %v", got, err)
	}
	if err := db.DropSuggestionClaim(ctx, id, false); err != nil {
		t.Fatal(err)
	}
	if got, err := db.SaveSuggestionTicks(ctx, "acme/app", []SuggestionKey{key}, t0); err != nil || got[key].Applied {
		t.Fatalf("dropped: %v %v", got, err)
	}
	if err := db.FinishSuggestion(ctx, id, nil, []string{"go.mod"}, true, "x", t0, t0); !errors.Is(err, ErrSuggestionClaimLost) {
		t.Fatalf("finish a dropped claim: %v", err)
	}
	id, ok, err = db.ClaimSuggestion(ctx, "acme/app", key, "routing.one_at_a_time", t0.Add(2*time.Minute))
	if err != nil || !ok {
		t.Fatalf("claim again: %v %v", ok, err)
	}
	// Left unfinished: taken over once SuggestionClaimFor has passed.
	late := t0.Add(2*time.Minute + SuggestionClaimFor + time.Second)
	if got, err := db.SaveSuggestionTicks(ctx, "acme/app", []SuggestionKey{key}, late); err != nil || got[key].Applied {
		t.Fatalf("a claim left unfinished no longer counts as applied: %v %v", got, err)
	}
	id2, ok, err := db.ClaimSuggestion(ctx, "acme/app", key, "routing.one_at_a_time", late)
	if err != nil || !ok || id2.ID != id.ID || id2.Noted {
		t.Fatalf("take over: %+v %v %v", id2, ok, err)
	}
	// The stalled copy can't note, finish or drop the claim it lost.
	if err := db.NoteSuggestion(ctx, id, nil, []string{"x"}); !errors.Is(err, ErrSuggestionClaimLost) {
		t.Fatalf("stalled copy's note: %v", err)
	}
	if err := db.FinishSuggestion(ctx, id, nil, []string{"x"}, true, "x", late, late); !errors.Is(err, ErrSuggestionClaimLost) {
		t.Fatalf("stalled copy's finish: %v", err)
	}
	if err := db.DropSuggestionClaim(ctx, id, false); err != nil {
		t.Fatal(err)
	}
	if err := db.FinishSuggestion(ctx, id2, []string{"a.go"}, []string{"a.go", "go.mod"}, true, "Most pull requests at once: 4", late, late.Add(7*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := db.ClaimSuggestion(ctx, "acme/app", key, "routing.one_at_a_time", late.Add(time.Hour)); err != nil || ok {
		t.Fatalf("made: never again: %v %v", ok, err)
	}
	if err := db.DropSuggestionClaim(ctx, id2, false); err != nil {
		t.Fatal(err)
	}
	list, err := db.SuggestionsApplied(ctx, "ACME/app")
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v %v", list, err)
	}
	a := list[0]
	if a.Rule != "file_clash" || a.Target != "go.mod" || a.Setting != "routing.one_at_a_time" || !a.Changed || a.Because != "Most pull requests at once: 4" ||
		string(a.Before) != `["a.go"]` || string(a.After) != `["a.go", "go.mod"]` || !a.AppliedAt.Equal(late) || !a.UndoUntil.Equal(late.Add(7*24*time.Hour)) {
		t.Fatalf("saved: %+v (before %s, after %s)", a, a.Before, a.After)
	}
	if _, _, err := db.ClaimSuggestion(ctx, "", key, "routing.first", t0); err == nil {
		t.Fatal("no repository: want an error")
	}
	if list, err := db.SuggestionsApplied(ctx, "acme/other"); err != nil || len(list) != 0 {
		t.Fatalf("other: %v %v", list, err)
	}
}

// A copy notes the change before it saves the setting; when it stops
// before finishing, the copy that takes the claim over gets the note, and
// dropping that claim with keepNote releases it at once and keeps the
// note, while a plain drop forgets it (#4987).
func TestSuggestionClaimNotes(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	key := SuggestionKey{Rule: "waits_on_task", Target: "#44"}
	c, ok, err := db.ClaimSuggestion(ctx, "acme/app", key, "routing.first", t0)
	if err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	if err := db.NoteSuggestion(ctx, c, nil, []string{"#44"}); err != nil {
		t.Fatal(err)
	}
	// The copy stops (or its finish fails): taken over later, with the note.
	late := t0.Add(SuggestionClaimFor + time.Second)
	c2, ok, err := db.ClaimSuggestion(ctx, "acme/app", key, "routing.first", late)
	if err != nil || !ok || !c2.Noted || c2.Before != nil || string(c2.After) != `["#44"]` {
		t.Fatalf("take over: %+v (after %s) %v %v", c2, c2.After, ok, err)
	}
	// Released with the note kept: claimed again at once, still noted.
	if err := db.DropSuggestionClaim(ctx, c2, true); err != nil {
		t.Fatal(err)
	}
	if got, err := db.SaveSuggestionTicks(ctx, "acme/app", []SuggestionKey{key}, late); err != nil || got[key].Applied {
		t.Fatalf("released: %v %v", got, err)
	}
	c3, ok, err := db.ClaimSuggestion(ctx, "acme/app", key, "routing.first", late.Add(time.Second))
	if err != nil || !ok || !c3.Noted || string(c3.After) != `["#44"]` {
		t.Fatalf("claimed after release: %+v %v %v", c3, ok, err)
	}
	// The stalled copies can't drop it.
	if err := db.DropSuggestionClaim(ctx, c2, false); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := db.ClaimSuggestion(ctx, "acme/app", key, "routing.first", late.Add(2*time.Second)); ok {
		t.Fatal("a stalled copy's drop released the claim another copy holds")
	}
	// A plain drop forgets the row and its note.
	if err := db.DropSuggestionClaim(ctx, c3, false); err != nil {
		t.Fatal(err)
	}
	c4, ok, err := db.ClaimSuggestion(ctx, "acme/app", key, "routing.first", late.Add(3*time.Second))
	if err != nil || !ok || c4.Noted || c4.After != nil {
		t.Fatalf("after a plain drop: %+v %v %v", c4, ok, err)
	}
}

// routing.first as last seen: a task taken off counts at that time (or at
// its end when that was earlier), Mergepace's own save dropping an ended
// task doesn't count and keeps the task it added as its own, and with
// nothing seen yet the settings' last save counts. The latest removal is
// kept, and goes with the row once old (#4987).
func TestSeeFirst(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	a := config.FirstTask{Ref: "#1", Until: t0.Add(5 * 24 * time.Hour)}
	b := config.FirstTask{Ref: "#2", Until: t0.Add(time.Hour)}
	saved := t0.Add(-40 * 24 * time.Hour)
	see := func(list []config.FirstTask, lastSaved time.Time, added *config.FirstTask, at time.Time) FirstSeen {
		t.Helper()
		fs, err := db.SeeFirst(ctx, "acme/app", list, lastSaved, added, at)
		if err != nil {
			t.Fatal(err)
		}
		return fs
	}
	if fs, err := db.SeeFirst(ctx, "Acme/App", []config.FirstTask{a, b}, saved, nil, t0); err != nil || !fs.RemovedAt.Equal(saved) || len(fs.Ours) != 0 {
		t.Fatalf("nothing seen yet: %+v %v, want the last save", fs, err)
	}
	if fs := see([]config.FirstTask{a, b}, time.Time{}, nil, t0.Add(time.Minute)); !fs.RemovedAt.Equal(saved) {
		t.Fatalf("unchanged: %+v", fs)
	}
	if fs := see([]config.FirstTask{b}, time.Time{}, nil, t0.Add(10*time.Minute)); !fs.RemovedAt.Equal(t0.Add(10 * time.Minute)) {
		t.Fatalf("taken off: %+v", fs)
	}
	// #2 ended an hour on and was gone by the next look, two hours on: it
	// counts at its end (it could have been taken off until then).
	if fs := see(nil, time.Time{}, nil, t0.Add(2*time.Hour)); !fs.RemovedAt.Equal(b.Until) {
		t.Fatalf("gone after its end: %+v", fs)
	}
	// Mergepace's own save dropping an ended task: not counted (the latest
	// removal stays), and the task it added is its own.
	c := config.FirstTask{Ref: "#3", Until: t0.Add(3 * time.Hour)}
	see([]config.FirstTask{c}, time.Time{}, nil, t0.Add(150*time.Minute))
	d := config.FirstTask{Ref: "#4", Until: t0.Add(8 * 24 * time.Hour)}
	fs := see([]config.FirstTask{d}, time.Time{}, &d, t0.Add(4*time.Hour))
	if !fs.RemovedAt.Equal(b.Until) || len(fs.Ours) != 1 || !fs.Ours[0].Until.Equal(d.Until) {
		t.Fatalf("Mergepace dropped an ended task: %+v, want the earlier removal and #4 its own", fs)
	}
	if fs := see([]config.FirstTask{d, a}, time.Time{}, nil, t0.Add(4*time.Hour+time.Minute)); len(fs.Ours) != 1 || fs.Ours[0].Ref != "#4" {
		t.Fatalf("a person added #1: %+v, want only #4 Mergepace's", fs)
	}
	// #4 renewed by a person (a new end): no longer Mergepace's.
	d2 := config.FirstTask{Ref: "#4", Until: d.Until.Add(time.Hour)}
	if fs := see([]config.FirstTask{d2, a}, time.Time{}, nil, t0.Add(5*time.Hour)); len(fs.Ours) != 0 {
		t.Fatalf("renewed by hand: %+v, want none Mergepace's", fs)
	}
	// Mergepace's save without a task still running: counted.
	e := config.FirstTask{Ref: "#5", Until: d.Until}
	if fs := see([]config.FirstTask{e}, time.Time{}, &e, t0.Add(6*time.Hour)); !fs.RemovedAt.Equal(t0.Add(6 * time.Hour)) {
		t.Fatalf("a running task missing from Mergepace's save: %+v", fs)
	}
	// Another repository; nothing saved anywhere.
	if fs, err := db.SeeFirst(ctx, "acme/other", nil, time.Time{}, nil, t0); err != nil || !fs.RemovedAt.IsZero() {
		t.Fatalf("other: %+v %v", fs, err)
	}
	if _, err := db.DeleteOldSuggestionTicks(ctx, t0.Add(6*time.Hour+SuggestionTicksKeep+time.Minute)); err != nil {
		t.Fatal(err)
	}
	if fs := see(nil, time.Time{}, nil, t0.Add(40*24*time.Hour)); !fs.RemovedAt.IsZero() {
		t.Fatalf("after the old rows went: %+v", fs)
	}
	if _, err := db.SeeFirst(ctx, " ", nil, time.Time{}, nil, t0); err == nil {
		t.Fatal("no repository: want an error")
	}
}

// An undone change's row goes, once: another repository's id refuses, a
// claim not finished isn't dropped, and the claim may be made again then
// (#4935).
func TestDropSuggestionApplied(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	key := SuggestionKey{Rule: "file_clash", Target: "go.mod"}
	c, ok, err := db.ClaimSuggestion(ctx, "acme/app", key, "routing.one_at_a_time", t0)
	if err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	if ok, err := db.DropSuggestionApplied(ctx, "acme/app", c.ID); err != nil || ok {
		t.Fatalf("unfinished claim dropped: %v %v", ok, err)
	}
	if err := db.FinishSuggestion(ctx, c, nil, []string{"go.mod"}, true, "x", t0, t0.Add(7*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if ok, err := db.DropSuggestionApplied(ctx, "acme/other", c.ID); err != nil || ok {
		t.Fatalf("another repository's id: %v %v", ok, err)
	}
	if ok, err := db.DropSuggestionApplied(ctx, "Acme/App", c.ID); err != nil || !ok {
		t.Fatalf("drop: %v %v", ok, err)
	}
	if ok, err := db.DropSuggestionApplied(ctx, "acme/app", c.ID); err != nil || ok {
		t.Fatalf("drop twice: %v %v", ok, err)
	}
	if list, err := db.SuggestionsApplied(ctx, "acme/app"); err != nil || len(list) != 0 {
		t.Fatalf("listed after undo: %v %v", list, err)
	}
	if _, ok, err := db.ClaimSuggestion(ctx, "acme/app", key, "routing.one_at_a_time", t0.Add(time.Hour)); err != nil || !ok {
		t.Fatalf("claim after undo: %v %v", ok, err)
	}
}

// A made change's notice is saved as delivered once marked: a new row
// isn't, a mark for another repository's id or for a claim not finished
// changes nothing, and a mark is saved (#4993).
func TestMarkSuggestionNotified(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	key := SuggestionKey{Rule: "file_clash", Target: "go.mod"}
	c, ok, err := db.ClaimSuggestion(ctx, "acme/app", key, "routing.one_at_a_time", t0)
	if err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	if err := db.MarkSuggestionNotified(ctx, "acme/app", c.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.FinishSuggestion(ctx, c, nil, []string{"go.mod"}, true, "x", t0, t0.Add(7*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	notified := func() bool {
		t.Helper()
		list, err := db.SuggestionsApplied(ctx, "acme/app")
		if err != nil || len(list) != 1 {
			t.Fatalf("list: %v %v", list, err)
		}
		return list[0].Notified
	}
	if notified() {
		t.Fatal("a new row (marked while its claim wasn't finished) counts as notified")
	}
	if err := db.MarkSuggestionNotified(ctx, "acme/other", c.ID); err != nil {
		t.Fatal(err)
	}
	if notified() {
		t.Fatal("another repository's mark counted")
	}
	if err := db.MarkSuggestionNotified(ctx, "Acme/App", c.ID); err != nil {
		t.Fatal(err)
	}
	if !notified() {
		t.Fatal("marked: want notified")
	}
}
