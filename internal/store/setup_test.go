package store

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/setupcheck"
)

// Setup results are kept one per repository in any case; an older result
// never replaces a newer one; KeepSetup drops uninstalled repositories'.
func TestSetupResults(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	if _, ok, err := db.LoadSetup(ctx, "acme/app"); err != nil || ok {
		t.Fatalf("nothing saved: %v %v", ok, err)
	}
	rows := []setupcheck.Row{{Key: setupcheck.KeyInstalled, State: setupcheck.Done, Title: "Installed"},
		{Key: setupcheck.KeyTaskLabel, State: setupcheck.Problem, Problem: "no_label", Title: "Label", Hint: "Add it"}}
	if err := db.SaveSetup(ctx, setupcheck.Result{Repo: "Acme/App", Rows: rows, Checked: now}); err != nil {
		t.Fatal(err)
	}
	got, ok, err := db.LoadSetup(ctx, "acme/app")
	if err != nil || !ok || got.Repo != "Acme/App" || !got.Checked.Equal(now) || len(got.Rows) != 2 || got.Rows[1] != rows[1] {
		t.Fatalf("saved: %+v %v %v", got, ok, err)
	}
	// An older check (a slow copy) doesn't replace it; a newer one does.
	if err := db.SaveSetup(ctx, setupcheck.Result{Repo: "acme/app", Rows: rows[:1], Checked: now.Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := db.LoadSetup(ctx, "ACME/APP"); len(got.Rows) != 2 {
		t.Fatalf("an older result replaced a newer one: %+v", got)
	}
	if err := db.SaveSetup(ctx, setupcheck.Result{Repo: "acme/app", Rows: rows[:1], Checked: now.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := db.LoadSetup(ctx, "acme/app"); len(got.Rows) != 1 {
		t.Fatalf("a newer result wasn't kept: %+v", got)
	}
	if err := db.SaveSetup(ctx, setupcheck.Result{Repo: "acme/gone", Rows: rows, Checked: now}); err != nil {
		t.Fatal(err)
	}
	// Several at once, in any case, by lower-case name; one with none
	// saved is left out.
	many, err := db.LoadSetups(ctx, []string{"ACME/App", "acme/gone", "acme/none"})
	if err != nil || len(many) != 2 || len(many["acme/app"].Rows) != 1 || len(many["acme/gone"].Rows) != 2 || many["acme/gone"].Repo != "acme/gone" {
		t.Fatalf("several: %+v %v", many, err)
	}
	if none, err := db.LoadSetups(ctx, nil); err != nil || len(none) != 0 {
		t.Fatalf("none asked: %+v %v", none, err)
	}
	if err := db.KeepSetup(ctx, []string{"ACME/app"}); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := db.LoadSetup(ctx, "acme/gone"); ok {
		t.Fatal("an uninstalled repository's rows are kept")
	}
	if _, ok, _ := db.LoadSetup(ctx, "acme/app"); !ok {
		t.Fatal("an installed repository's rows were dropped")
	}
	if err := db.KeepSetup(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := db.LoadSetup(ctx, "acme/app"); ok {
		t.Fatal("no repositories installed: rows are kept")
	}
}

// What Mergepace noted (#1297) is saved with the result: a note alone
// leaves the rows and shows no check; each fact keeps its newest note,
// whichever result is newer; first run done keeps the earliest; a fact
// never noted reads as not read; KeepSetup drops it with the rows.
func TestSetupNoted(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	// A note before any check: saved, with no check.
	if err := db.SaveSetup(ctx, setupcheck.Result{Repo: "acme/app", Noted: setupcheck.Noted{CheckPosted: setupcheck.No, CheckPostedAt: now}}); err != nil {
		t.Fatal(err)
	}
	got, ok, err := db.LoadSetup(ctx, "Acme/App")
	if err != nil || !ok || !got.Checked.IsZero() || len(got.Rows) != 0 || got.Noted.Posted() != setupcheck.No || !got.Noted.CheckPostedAt.Equal(now) {
		t.Fatalf("a note alone: %+v %v %v", got, ok, err)
	}
	if got.Noted.IssueAt != (time.Time{}) || got.Noted.FirstRunDone != (time.Time{}) {
		t.Fatalf("facts never noted read as noted: %+v", got.Noted)
	}
	// A check keeps the note; then an older check (a slow copy) carrying
	// a newer note keeps the rows and takes the note.
	rows := []setupcheck.Row{{Key: setupcheck.KeyInstalled, State: setupcheck.Done, Title: "Installed"}}
	if err := db.SaveSetup(ctx, setupcheck.Result{Repo: "Acme/App", Rows: rows, Checked: now}); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := db.LoadSetup(ctx, "acme/app"); len(got.Rows) != 1 || !got.Checked.Equal(now) || got.Repo != "Acme/App" || got.Noted.Posted() != setupcheck.No {
		t.Fatalf("a check dropped the note: %+v", got)
	}
	later := now.Add(time.Minute)
	if err := db.SaveSetup(ctx, setupcheck.Result{Repo: "acme/app", Checked: now.Add(-time.Hour), Noted: setupcheck.Noted{
		CheckPosted: setupcheck.Yes, CheckPostedAt: later, IssueRefused: setupcheck.IssueIssuesOff, IssueAt: later, FirstRunDone: later}}); err != nil {
		t.Fatal(err)
	}
	got, _, _ = db.LoadSetup(ctx, "acme/app")
	if len(got.Rows) != 1 || !got.Checked.Equal(now) || got.Repo != "Acme/App" {
		t.Fatalf("an older check replaced the rows: %+v", got)
	}
	if got.Noted.Posted() != setupcheck.Yes || got.Noted.IssueRefused != setupcheck.IssueIssuesOff || !got.Noted.FirstRunDone.Equal(later) {
		t.Fatalf("newer notes not kept: %+v", got.Noted)
	}
	// Older notes change nothing, except an earlier first run done; a
	// note-only save leaves the rows.
	if err := db.SaveSetup(ctx, setupcheck.Result{Repo: "acme/app", Noted: setupcheck.Noted{
		CheckPosted: setupcheck.No, CheckPostedAt: now, IssueRefused: "", IssueAt: now, FirstRunDone: now}}); err != nil {
		t.Fatal(err)
	}
	got, _, _ = db.LoadSetup(ctx, "acme/app")
	if len(got.Rows) != 1 || got.Noted.Posted() != setupcheck.Yes || got.Noted.IssueRefused != setupcheck.IssueIssuesOff || !got.Noted.FirstRunDone.Equal(now) {
		t.Fatalf("older notes: %+v", got)
	}
	// The issue written again: "" (it worked) is a fact, not "not read".
	if err := db.SaveSetup(ctx, setupcheck.Result{Repo: "acme/app", Noted: setupcheck.Noted{IssueAt: later.Add(time.Minute)}}); err != nil {
		t.Fatal(err)
	}
	many, err := db.LoadSetups(ctx, []string{"ACME/app"})
	if n := many["acme/app"].Noted; err != nil || n.IssueRefused != "" || !n.IssueAt.Equal(later.Add(time.Minute)) || n.Posted() != setupcheck.Yes {
		t.Fatalf("several: %+v %v", many, err)
	}
	// A NotRead with a time reads as not read, and as newer than the
	// older Yes.
	aside := later.Add(2 * time.Minute)
	if err := db.SaveSetup(ctx, setupcheck.Result{Repo: "acme/app", Noted: setupcheck.Noted{CheckPosted: setupcheck.NotRead, CheckPostedAt: aside}}); err != nil {
		t.Fatal(err)
	}
	got, _, _ = db.LoadSetup(ctx, "acme/app")
	if got.Noted.Posted() != setupcheck.NotRead || !got.Noted.CheckPostedAt.Equal(aside) {
		t.Fatalf("not read with a time: %+v", got.Noted)
	}
	if err := db.KeepSetup(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := db.LoadSetup(ctx, "acme/app"); ok {
		t.Fatal("an uninstalled repository's notes are kept")
	}
}

// A refused re-run of main's failed jobs (#4307) is saved with the result,
// so every copy and a restart read it: never noted reads as not noted, the
// newer note wins whichever result is newer, an older one changes nothing,
// and an accepted re-run later clears it.
func TestSetupRerunRefused(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	rows := []setupcheck.Row{{Key: setupcheck.KeyInstalled, State: setupcheck.Done, Title: "Installed"}}
	if err := db.SaveSetup(ctx, setupcheck.Result{Repo: "acme/app", Rows: rows, Checked: now}); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := db.LoadSetup(ctx, "acme/app"); !got.Noted.RerunAt.IsZero() || got.Noted.RerunRefused {
		t.Fatalf("never noted reads as noted: %+v", got.Noted)
	}
	if err := db.SaveSetup(ctx, setupcheck.Result{Repo: "acme/app", Noted: setupcheck.Noted{RerunRefused: true, RerunAt: now}}); err != nil {
		t.Fatal(err)
	}
	got, _, _ := db.LoadSetup(ctx, "ACME/app")
	if !got.Noted.RerunRefused || !got.Noted.RerunAt.Equal(now) || len(got.Rows) != 1 {
		t.Fatalf("refusal not kept, or the rows changed: %+v", got)
	}
	// An older accepted re-run (a slow copy) changes nothing.
	if err := db.SaveSetup(ctx, setupcheck.Result{Repo: "acme/app", Noted: setupcheck.Noted{RerunAt: now.Add(-time.Minute)}}); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := db.LoadSetup(ctx, "acme/app"); !got.Noted.RerunRefused || !got.Noted.RerunAt.Equal(now) {
		t.Fatalf("an older note won: %+v", got.Noted)
	}
	// A newer check without the note keeps it.
	if err := db.SaveSetup(ctx, setupcheck.Result{Repo: "acme/app", Rows: rows, Checked: now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := db.LoadSetup(ctx, "acme/app"); !got.Noted.RerunRefused {
		t.Fatalf("a check dropped the refusal: %+v", got.Noted)
	}
	// Accepted later: cleared.
	later := now.Add(2 * time.Minute)
	if err := db.SaveSetup(ctx, setupcheck.Result{Repo: "acme/app", Noted: setupcheck.Noted{RerunAt: later}}); err != nil {
		t.Fatal(err)
	}
	many, err := db.LoadSetups(ctx, []string{"acme/APP"})
	if n := many["acme/app"].Noted; err != nil || n.RerunRefused || !n.RerunAt.Equal(later) {
		t.Fatalf("accepted later: %+v %v", many, err)
	}
}
