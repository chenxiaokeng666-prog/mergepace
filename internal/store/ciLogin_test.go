package store

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/launcher"
)

func TestStartsByRun(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	l := testLauncher(t, "l-ci000000001", "acme/app")
	l.Host, l.RepoID, l.Kind, l.Role, l.Tier, l.URL = "github.com", "4242", launcher.KindStartEvent, launcher.RoleReviewer, "strong", "mergepace.yml"
	if err := db.SaveLauncher(ctx, l); err != nil {
		t.Fatal(err)
	}
	other := testLauncher(t, "l-hook0000001", "acme/app")
	if err := db.SaveLauncher(ctx, other); err != nil {
		t.Fatal(err)
	}
	for i, st := range []launcher.Start{
		{ID: "s-00000000c1", Repo: "acme/app", LauncherID: l.ID, Role: launcher.RoleReviewer, Rule: "review", PR: 42, At: now, Result: launcher.ResultPending},
		{ID: "s-00000000c2", Repo: "acme/app", LauncherID: other.ID, Role: launcher.RoleBuilder, Rule: "new_work", At: now, Result: launcher.ResultPending},
	} {
		if err := db.AddStart(ctx, st); err != nil {
			t.Fatal(err)
		}
		if _, err := db.SetStartOutcome(ctx, st.Repo, st.ID, launcher.ResultSent, []string{"9001", "9002"}[i], ""); err != nil {
			t.Fatal(err)
		}
	}
	got, err := db.StartsByRun(ctx, launcher.KindStartEvent, "9001")
	if err != nil || len(got) != 1 {
		t.Fatalf("StartsByRun = %+v, %v; want one start", got, err)
	}
	// Why it was made comes with it, so ci-login reads it once.
	want := CIStart{Repo: "acme/app", ID: "s-00000000c1", Role: "reviewer", Rule: "review", PR: 42, LauncherID: l.ID, Workflow: "mergepace.yml",
		Tier: "strong", Host: "github.com", RepoID: "4242"}
	g := got[0]
	g.At = time.Time{}
	if g != want || !got[0].At.Equal(now) {
		t.Fatalf("StartsByRun = %+v, want %+v at %v", got[0], want, now)
	}
	// Only starts of the kind asked for, by their exact run ID.
	for _, run := range []string{"9002", "900", "", strings.Repeat("9", 300)} {
		if got, err := db.StartsByRun(ctx, launcher.KindStartEvent, run); err != nil || len(got) != 0 {
			t.Fatalf("StartsByRun(%q) = %+v, %v; want none", run, got, err)
		}
	}
	// A start whose run ID wasn't saved (still pending, or sent with none)
	// matches no run, even if the query is asked for an empty run ID.
	for _, st := range []launcher.Start{
		{ID: "s-00000000c3", Repo: "acme/app", LauncherID: l.ID, Role: launcher.RoleReviewer, Rule: "review", At: now, Result: launcher.ResultPending},
		{ID: "s-00000000c4", Repo: "acme/app", LauncherID: l.ID, Role: launcher.RoleBuilder, Rule: "new_work", At: now, Result: launcher.ResultPending},
	} {
		if err := db.AddStart(ctx, st); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.SetStartOutcome(ctx, "acme/app", "s-00000000c4", launcher.ResultSent, "", ""); err != nil {
		t.Fatal(err)
	}
	if got, err := db.startsByRun(ctx, launcher.KindStartEvent, ""); err != nil || len(got) != 0 {
		t.Fatalf("query for an empty run ID = %+v, %v; want none", got, err)
	}
	// A removed launcher's starts give no key.
	if _, err := db.DeleteLauncher(ctx, "acme/app", l.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := db.StartsByRun(ctx, launcher.KindStartEvent, "9001"); err != nil || len(got) != 0 {
		t.Fatalf("after removing its launcher: %+v, %v; want none", got, err)
	}
}

func TestUseCIToken(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	use := func(tok, repo, start string, until, at time.Time) bool {
		t.Helper()
		ok, err := db.UseCIToken(ctx, tok, repo, start, until, at)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !use("iss|a", "acme/app", "s-1", now.Add(time.Hour), now) {
		t.Fatal("a new token was refused")
	}
	if use("iss|a", "acme/app", "s-2", now.Add(time.Hour), now) {
		t.Fatal("a token was exchanged twice")
	}
	if use("iss|b", "Acme/App", "s-1", now.Add(time.Hour), now) {
		t.Fatal("a start got a second key")
	}
	if !use("iss|b", "acme/app", "s-2", now.Add(time.Hour), now) {
		t.Fatal("another token for another start was refused")
	}
	// Records past their time are dropped: the token can't be used anyway.
	if !use("iss|a", "acme/app", "s-1", now.Add(3*time.Hour), now.Add(2*time.Hour)) {
		t.Fatal("an expired record still refuses")
	}
	if _, err := db.UseCIToken(ctx, "", "acme/app", "s-9", now, now); err == nil {
		t.Fatal("an empty token ID was saved")
	}
	if _, err := db.UseCIToken(ctx, strings.Repeat("x", 501), "acme/app", "s-9", now, now); err == nil {
		t.Fatal("a too long token ID was saved")
	}
}
