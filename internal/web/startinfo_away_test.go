package web

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/oauth"
	"github.com/mergepace/mergepace/internal/prompts"
	"github.com/mergepace/mergepace/internal/settings"
)

// While away mode is on, the planner's start_info text says to wait and to
// write "Waiting: the owner is away until <date>." once; with it off or
// ended, or without saved settings, the text is as before.
func TestStartInfoPlannerAway(t *testing.T) {
	t.Parallel()
	_, app, db, ask := startInfoApp(t)
	now := app.Now()
	db.starts = append(db.starts,
		launcher.Start{ID: "s-00000000e1", Repo: "acme/app", Role: launcher.RolePlanner, Rule: "question", Task: "#7", At: now.Add(-time.Minute), Result: launcher.ResultPending})
	app.Launch.Store = db
	octo := context.WithValue(context.Background(), mcpUserKey{}, &oauth.User{Login: "octo", ID: 1})
	plain := strings.TrimRight(prompts.Planner("acme/app", "", "", ""), "\n")

	// Ended: as today.
	until := now.Add(72 * time.Hour)
	set := func(edit func(st *settings.Settings)) {
		t.Helper()
		if _, _, err := app.Settings.Update("acme/app", edit); err != nil {
			t.Fatal(err)
		}
	}
	setAway := func(st *settings.Settings) {
		if err := settings.SetAway(st, "octo", until, settings.AwayChoices{}, now); err != nil {
			t.Fatal(err)
		}
	}
	set(setAway)
	set(func(st *settings.Settings) {
		if !settings.EndAway(st, now) {
			t.Fatal("away mode didn't end")
		}
	})
	if got := app.awayEnds("acme/app"); !got.IsZero() {
		t.Fatalf("an ended away mode gave %v", got)
	}
	if got := app.awayEnds("acme/other"); !got.IsZero() {
		t.Fatalf("a repository with no settings gave %v", got)
	}

	// On: one more paragraph with the end date.
	set(setAway)
	if app.awayEnds("acme/app").IsZero() {
		t.Fatal("awayEnds zero after SetAway")
	}
	got, err := ask(octo, `{"start_id":"s-00000000e1"}`)
	if err != nil {
		t.Fatal(err)
	}
	day := until.UTC().Format("2 January")
	want := `"Waiting: the owner is away until ` + day + `."`
	if !strings.Contains(got.RoleText, want) || !strings.Contains(got.RoleText, "The owner is away until "+day+".") {
		t.Fatalf("planner text lacks %s:\n%s", want, got.RoleText)
	}
	if !strings.HasPrefix(got.RoleText, plain[:200]) || strings.Count(got.RoleText, "Waiting:") != 1 {
		t.Fatalf("planner text changed beyond the away paragraph:\n%s", got.RoleText)
	}
}
