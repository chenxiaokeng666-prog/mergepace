package web

import (
	"context"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/levels"
	"github.com/mergepace/mergepace/internal/mergerule"
	"github.com/mergepace/mergepace/internal/settings"
)

func TestRulesSaveBothParts(t *testing.T) {
	t.Parallel()

	site, app := settingsSite(t)
	c := noFollow()
	base := app.Settings.Base.Merge.Default.Kind

	// Nothing changed: nothing saved, and the repository keeps following
	// the server's settings.
	resp, _ := sendForm(t, c, site.URL, openRules(t, c, site.URL))
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/r/acme/app/rules?saved=all&unchanged=1#save-bar" {
		t.Fatalf("no change: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	if _, ok := app.Settings.Get("acme/app"); ok {
		t.Fatal("a Save that changed nothing saved settings")
	}

	// Only the hand-out part: the merge rules stay the server's.
	v := openRules(t, c, site.URL)
	v.Set("label", "ready")
	if resp, _ := sendForm(t, c, site.URL, v); resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/r/acme/app/rules?saved=all&changed=label#save-bar" {
		t.Fatalf("hand-out only: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	if st, _ := app.Settings.Get("acme/app"); st.Label != "ready" || st.Merge != nil {
		t.Fatalf("hand-out only saved %q, rules %+v", st.Label, st.Merge)
	}
	if _, body := get(t, c, site.URL+"/r/acme/app/rules?saved=all"); !strings.Contains(body, "Saved. Agents get the new rules and settings") {
		t.Fatalf("no Saved.:\n%s", body)
	}

	// Only the rule lines (stricter): the hand-out settings stay.
	v = openRules(t, c, site.URL)
	sendLines(t, app, v)
	v.Set("default_then", mergerule.People)
	if resp, body := sendForm(t, c, site.URL, v); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("rules only: %d\n%s", resp.StatusCode, body)
	}
	if st, _ := app.Settings.Get("acme/app"); st.Label != "ready" || st.Merge == nil || st.Merge.Default.Kind != mergerule.People {
		t.Fatalf("rules only: %q %+v (server's %s)", st.Label, st.Merge, base)
	}

	// Both parts at once.
	v = openRules(t, c, site.URL)
	v.Set("label", "go")
	v.Set("claim_minutes", "90")
	sendLines(t, app, v)
	v.Set("default_then", mergerule.Never)
	if resp, body := sendForm(t, c, site.URL, v); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("both: %d\n%s", resp.StatusCode, body)
	}
	if st, _ := app.Settings.Get("acme/app"); st.Label != "go" || st.ClaimMinutes != 90 || st.Merge.Default.Kind != mergerule.Never {
		t.Fatalf("both: %+v %+v", st, st.Merge)
	}
	if got := routerCfg(t, app.Router, "acme/app"); got.Tasks.Label != "go" || got.Merge.Default.Kind != mergerule.Never {
		t.Fatalf("router: %q %s", got.Tasks.Label, got.Merge.Default.Kind)
	}
}

// A problem in either part saves neither, and says which part.
func TestRulesSaveRefusesBoth(t *testing.T) {
	t.Parallel()

	site, app := settingsSite(t)
	c := noFollow()
	v := openRules(t, c, site.URL)
	v.Set("reviewers", "review-bot")
	v.Set("claim_minutes", "many")
	resp, body := sendForm(t, c, site.URL, v)
	if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Nothing was saved. In “How work is handed out”: Type a whole number") {
		t.Fatalf("bad number: %d\n%s", resp.StatusCode, body)
	}
	if _, ok := app.Settings.Get("acme/app"); ok {
		t.Fatal("saved one part")
	}
	// The changes typed stay on the page.
	if !strings.Contains(body, `name="reviewer" value="review-bot" checked`) || !strings.Contains(body, "Not saved yet") {
		t.Fatalf("trusted reviewer accounts not kept as typed:\n%s", body)
	}
}

// A part that changed since the page was shown saves nothing (neither
// part), comes back as it is now, and the page says which part.
func TestRulesSaveStale(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		change func(*settings.Settings)
		says   string
	}{
		{"rules", func(st *settings.Settings) {
			p, _ := mergerule.Preset("people_approve")
			st.Merge = &p
		}, "Nothing was saved: the merge rules changed since you opened the page. They now show"},
		{"hand-out", func(st *settings.Settings) { st.ClaimMinutes = 30 },
			"Nothing was saved: the settings under “How work is handed out” changed since you opened the page. They now show"},
		{"both", func(st *settings.Settings) {
			p, _ := mergerule.Preset("people_approve")
			st.Merge, st.ClaimMinutes = &p, 30
		}, "Nothing was saved: the merge rules and the settings under “How work is handed out” changed since you opened the page. Both now show"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			site, app := settingsSite(t)
			c := noFollow()
			v := openRules(t, c, site.URL)
			v.Set("label", "mine")
			sendLines(t, app, v)
			v.Set("default_then", mergerule.Never)
			// Someone else saves meanwhile.
			if _, _, err := app.Settings.Update("acme/app", tc.change); err != nil {
				t.Fatal(err)
			}
			was, _ := app.Settings.Get("acme/app")
			resp, body := sendForm(t, c, site.URL, v)
			if resp.StatusCode != http.StatusConflict || !strings.Contains(body, tc.says) {
				t.Fatalf("%d\n%s", resp.StatusCode, body)
			}
			if now, _ := app.Settings.Get("acme/app"); now.Label != was.Label || !reflect.DeepEqual(now.Merge, was.Merge) {
				t.Fatalf("saved: %+v", now)
			}
		})
	}
}

// Whatever either part loosens is listed in one "Looser:" confirmation;
// nothing is saved before "Use it" sends exactly those lines back.
func TestRulesSaveLooser(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name          string
		rules, label  bool
		wantLines     []string
		wantNotSaying string
	}{
		{name: "rules", rules: true, wantLines: []string{`Looser: "Everything else" was a reviewer agent, now the agent merges it.`}, wantNotSaying: "question label"},
		{name: "hand-out", label: true, wantLines: []string{"the question label was"}},
		{name: "both", rules: true, label: true, wantLines: []string{"the question label was", `Looser: "Everything else" was a reviewer agent, now the agent merges it.`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			site, app := settingsSite(t)
			c := noFollow()
			v := openRules(t, c, site.URL)
			if tc.rules {
				sendLines(t, app, v)
				v.Set("default_then", mergerule.AgentMerges)
			}
			if tc.label {
				v.Set("question_label", "asked")
			}
			resp, body := sendForm(t, c, site.URL, v)
			confirm, action, ok := confirmIn(body)
			if resp.StatusCode != http.StatusConflict || !ok || action != saveAllAction || !strings.Contains(body, "Nothing is saved yet. This change is looser:") {
				t.Fatalf("no Looser: %d\n%s", resp.StatusCode, body)
			}
			for _, l := range tc.wantLines {
				if !strings.Contains(confirm, l) {
					t.Errorf("Looser: lines %q lack %q", confirm, l)
				}
			}
			if tc.wantNotSaying != "" && strings.Contains(confirm, tc.wantNotSaying) {
				t.Errorf("Looser: lines %q say %q", confirm, tc.wantNotSaying)
			}
			if tc.rules && tc.label && strings.Count(body, "Nothing is saved yet. This change is looser:") != 1 {
				t.Error("more than one Looser: confirmation")
			}
			if _, ok := app.Settings.Get("acme/app"); ok {
				t.Fatal("saved before Use it")
			}
			// "Use it" with other lines (a page from before): asks again.
			v.Set("confirm", "Looser: something else")
			if resp, _ := sendForm(t, c, site.URL, v); resp.StatusCode != http.StatusConflict {
				t.Fatalf("other lines: %d", resp.StatusCode)
			}
			if _, ok := app.Settings.Get("acme/app"); ok {
				t.Fatal("saved with other lines")
			}
			// The page with the confirmation sends everything again, with
			// those lines.
			w := pageForm(t, body)
			w.Set("repo", "acme/app")
			w.Set("action", action)
			if tc.rules {
				// The page shows no lines: a client that sends them sends
				// them again.
				sendLines(t, app, w)
				w.Set("default_then", mergerule.AgentMerges)
			}
			if resp, body := sendForm(t, c, site.URL, w); resp.StatusCode != http.StatusSeeOther {
				t.Fatalf("Use it: %d\n%s", resp.StatusCode, body)
			}
			st, _ := app.Settings.Get("acme/app")
			if tc.label && st.QuestionLabel != "asked" {
				t.Errorf("question label %q", st.QuestionLabel)
			}
			if tc.rules != (st.Merge != nil && st.Merge.Default.Kind == mergerule.AgentMerges) {
				t.Errorf("rules %+v", st.Merge)
			}
		})
	}
}

// The Save checks admin access as the forms' own Saves do.
func TestRulesSaveOnlyAdmins(t *testing.T) {
	t.Parallel()

	site, app := connectorApp(t, "write")
	browser, _ := signIn(t, site, "good")
	_, body := get(t, browser, site.URL+"/r/acme/app/rules?open=more")
	if strings.Contains(body, `value="save_all"`) {
		t.Fatal("Save shown to someone who can't save")
	}
	v := url.Values{"repo": {"acme/app"}, "action": {saveAllAction}, "label": {"x"}, "min_agents": {"1"},
		"target_merge_hours": {"2"}, "claim_minutes": {"60"}, "n": {"0"}, "default_then": {mergerule.AgentMerges}}
	resp, _ := sendForm(t, browser, site.URL, v)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("write access: %d", resp.StatusCode)
	}
	if _, ok := app.Settings.Get("acme/app"); ok {
		t.Fatal("saved without admin access")
	}
}

// Ticking "Only another person's approval counts" through the one Save
// says what got stricter after the save, as "Save rules" used to.
func TestRulesSaveReviewChange(t *testing.T) {
	t.Parallel()

	site, app := settingsSite(t)
	c := noFollow()
	v := openRules(t, c, site.URL)
	v.Set("review_other_person", "1")
	resp, body := sendForm(t, c, site.URL, v)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("save: %d\n%s", resp.StatusCode, body)
	}
	if st, _ := app.Settings.Get("acme/app"); st.Merge == nil || !st.Merge.Review.OtherPerson {
		t.Fatalf("not saved: %+v", st.Merge)
	}
	loc := resp.Header.Get("Location")
	if !strings.Contains(loc, "review=stricter") {
		t.Fatalf("redirect %s", loc)
	}
	_, body = get(t, c, site.URL+loc)
	bar := strings.Index(body, `id="save-bar"`)
	if bar < 0 || !strings.Contains(body[bar:], "Stricter: an approval through Mergepace counts only from another person") {
		t.Fatalf("no Stricter: line in the bar:\n%s", body)
	}
}

// A Save without a part's version (a page from before, or a hand-made
// post) saves nothing: fail closed.
func TestRulesSaveMissingVersion(t *testing.T) {
	t.Parallel()

	for _, field := range []string{"v", "hv"} {
		t.Run(field, func(t *testing.T) {
			site, app := settingsSite(t)
			c := noFollow()
			v := openRules(t, c, site.URL)
			v.Set("label", "mine")
			sendLines(t, app, v)
			v.Set("default_then", mergerule.Never)
			v.Del(field)
			resp, body := sendForm(t, c, site.URL, v)
			if resp.StatusCode != http.StatusConflict || !strings.Contains(body, "Nothing was saved") {
				t.Fatalf("%d\n%s", resp.StatusCode, body)
			}
			if _, ok := app.Settings.Get("acme/app"); ok {
				t.Fatal("saved without a version")
			}
		})
	}
}

// Loosening only the brake ("Slow merging down") through the one Save
// asks first, as the rule lines' own Save does, and saves only once "Use
// it" sends those lines back.
func TestRulesSaveBrakeLooser(t *testing.T) {
	t.Parallel()

	site, app := settingsSite(t)
	c := noFollow()
	v := openRules(t, c, site.URL)
	v.Set("stop_after_break", mergerule.StopOff)
	resp, body := sendForm(t, c, site.URL, v)
	confirm, action, ok := confirmIn(body)
	want := "Looser: after a merge breaks main: " + mergerule.StopTitle(mergerule.StopOff)
	if resp.StatusCode != http.StatusConflict || !ok || action != saveAllAction || !strings.Contains(confirm, want) {
		t.Fatalf("no brake Looser: %d %q\n%s", resp.StatusCode, confirm, body)
	}
	if _, ok := app.Settings.Get("acme/app"); ok {
		t.Fatal("saved before Use it")
	}
	w := pageForm(t, body)
	w.Set("repo", "acme/app")
	w.Set("action", action)
	if resp, body := sendForm(t, c, site.URL, w); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("Use it: %d\n%s", resp.StatusCode, body)
	}
	if st, _ := app.Settings.Get("acme/app"); st.Merge == nil || st.Merge.StopAfterBreak != mergerule.StopOff {
		t.Fatalf("brake not saved: %+v", st.Merge)
	}
}

// With merge rules set at the organization and none on the repository
// (#2839), the Rules page's one Save compares the rule lines with the rules
// the levels above put in force, as the page showed them: it saves, with
// no "changed since", and the inherited rules stay inherited.
func TestRulesSaveUnderInheritedRules(t *testing.T) {
	t.Parallel()

	site, app := settingsSite(t)
	fl := heldLevels(app)
	app.UseLevels(func(context.Context) bool { return true }, func() LevelsStore { return fl })
	fl.set(&fl.org, levelsOrg, levels.Merge, levels.Entry{Value: levelsMerges})
	c := noFollow()
	v := openRules(t, c, site.URL)
	v.Set("label", "go")
	resp, body := sendForm(t, c, site.URL, v)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("save: %d\n%s", resp.StatusCode, body)
	}
	got := heldWritten(fl)
	if got[levels.Label] != "go" {
		t.Errorf("label at the level: %+v", got)
	}
	if p, ok := got[levels.Merge]; ok {
		t.Errorf("the organization's rules were saved as the repository's own: %+v", p)
	}
	if st, _ := app.Settings.Get("acme/app"); st.Merge != nil {
		t.Errorf("repo_settings has its own rules: %+v", st.Merge)
	}

	// Changing a rule line saves it as the repository's own, over the
	// organization's.
	v = openRules(t, c, site.URL)
	sendLines(t, app, v)
	v.Set("default_then", mergerule.Never)
	if resp, body := sendForm(t, c, site.URL, v); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("save of a rule line: %d\n%s", resp.StatusCode, body)
	}
	if p, ok := heldWritten(fl)[levels.Merge].(mergerule.Policy); !ok || p.Default.Kind != mergerule.Never {
		t.Fatalf("merge rules at the level: %+v", heldWritten(fl)[levels.Merge])
	}
}

// The Rules page's one Save while the levels above can't be read saves
// nothing, the hand-out part included, and says to try again (fail closed).
func TestRulesSaveLevelsAboveUnreadable(t *testing.T) {
	t.Parallel()

	site, app := settingsSite(t)
	fl := heldLevels(app)
	app.UseLevels(func(context.Context) bool { return true }, func() LevelsStore { return fl })
	fl.set(&fl.org, levelsOrg, levels.Merge, levels.Entry{Value: levelsMerges})
	c := noFollow()
	v := openRules(t, c, site.URL)
	v.Set("label", "go")
	fl.setFail(true)
	resp, body := sendForm(t, c, site.URL, v)
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(body, "Ask again in a minute.") {
		t.Fatalf("levels down: %d\n%s", resp.StatusCode, body)
	}
	if len(fl.savesMade()) != 0 {
		t.Fatal("saved while the levels above couldn't be read")
	}
	if _, ok := app.Settings.Get("acme/app"); ok {
		t.Fatal("repo_settings saved while the levels above couldn't be read")
	}
}
