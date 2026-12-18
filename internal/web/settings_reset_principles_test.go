package web

import (
	"context"
	"html"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agentrules"
	"github.com/mergepace/mergepace/internal/settings"
	"github.com/mergepace/mergepace/internal/store"
)

// "Use the defaults" on Rules keeps the repository's principles and its
// stricter overrides: they have their own Remove and Undo, and dropping a
// Block-merge principle here would loosen the merge rules check with no
// "Looser:" line (#4513). It holds with levels on and off, and for a row
// holding only principles, which the reset would otherwise clear.
func TestSettingsResetKeepsPrinciples(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		levels bool
		label  string // "" saves only the principles: the row the reset would clear
	}{
		{name: "only principles, levels off"},
		{name: "with other settings, levels off", label: "go"},
		{name: "levels on", levels: true, label: "go"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			site, app := settingsSite(t)
			if tc.levels {
				app.levelsRepoOf = func(context.Context, string, repoIDRead) (store.Repository, error) {
					return store.Repository{Host: "github.com", OwnerID: "5", RepoID: "9", OwnerLogin: "acme", Name: "acme/app"}, nil
				}
				fl := &fakeLevels{version: 1}
				app.UseLevels(func(context.Context) bool { return true }, func() LevelsStore { return fl })
			}
			c := noFollow()
			st := settings.From("acme/app", app.Settings.Base)
			if tc.label != "" {
				st.Label = tc.label
			}
			st.AgentRules = []agentrules.Block{
				{Title: "Tests first", Text: "Every change ships with its tests.", Principle: agentrules.Principle{CheckedBy: agentrules.ByReviewer, WhenFails: agentrules.BlockMerge}},
				{Title: "Plain words", Text: "No jargon on pages."},
			}
			st.PrincipleOverrides = []agentrules.Override{{Principle: "server:p1", WhenFails: agentrules.SendBack}}
			st.UpdatedAt = time.Now()
			if err := app.Settings.Set(st); err != nil {
				t.Fatal(err)
			}
			was, ok := app.Settings.Get("acme/app")
			if !ok || len(was.AgentRules) != 2 || was.AgentRules[0].ID == "" || was.AgentRulesNext == 0 {
				t.Fatalf("set up: %+v", was)
			}

			reset := url.Values{"repo": {"acme/app"}, "action": {"reset"}}
			resp, body := sendForm(t, c, site.URL, reset)
			if m := regexp.MustCompile(`name="confirm" value="([^"]*)"`).FindStringSubmatch(body); resp.StatusCode == http.StatusOK && m != nil {
				// "Looser:" for the other settings first: confirm it.
				reset.Set("confirm", html.UnescapeString(m[1]))
				resp, body = sendForm(t, c, site.URL, reset)
			}
			if resp.StatusCode != http.StatusSeeOther {
				t.Fatalf("reset: %d\n%s", resp.StatusCode, body)
			}
			got, ok := app.Settings.Get("acme/app")
			if !ok {
				t.Fatal("the reset removed the row with the principles")
			}
			if !reflect.DeepEqual(got.AgentRules, was.AgentRules) {
				t.Errorf("the reset changed the principles:\n got %+v\nwant %+v", got.AgentRules, was.AgentRules)
			}
			if !reflect.DeepEqual(got.PrincipleOverrides, was.PrincipleOverrides) {
				t.Errorf("the reset changed the stricter overrides: got %+v, want %+v", got.PrincipleOverrides, was.PrincipleOverrides)
			}
			if got.AgentRulesNext != was.AgentRulesNext {
				t.Errorf("next principle number %d after the reset, want %d", got.AgentRulesNext, was.AgentRulesNext)
			}
			if tc.label != "" && !tc.levels && got.Label == tc.label { // with levels on, the level holds the label
				t.Errorf("the reset kept the label %q", got.Label)
			}
		})
	}
}
