package web

import (
	"net/http"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/mergerule"
	"github.com/mergepace/mergepace/internal/settings"
)

// The hand-out part's "Use the defaults" lists what gets looser in the
// Save/Discard bar's "Looser:" box first, and its "Use it" clears.
func TestRulesHandoutDefaultsLooser(t *testing.T) {
	t.Parallel()

	site, app := settingsSite(t)
	c := noFollow()
	if _, _, err := app.Settings.Update("acme/app", func(st *settings.Settings) { st.QuestionLabel = "asked" }); err != nil {
		t.Fatal(err)
	}
	v := openRules(t, c, site.URL)
	v.Set("action", "reset")
	resp, body := sendForm(t, c, site.URL, v)
	confirm, action, ok := confirmIn(body)
	if resp.StatusCode != http.StatusOK || !ok || action != "reset" || !strings.Contains(confirm, `Looser: the question label was "asked"`) {
		t.Fatalf("no Looser: box in the bar: %d %q %s\n%s", resp.StatusCode, confirm, action, body)
	}
	if st, _ := app.Settings.Get("acme/app"); st.QuestionLabel != "asked" {
		t.Fatal("cleared before Use it")
	}
	w := pageForm(t, body)
	w.Set("repo", "acme/app")
	w.Set("action", action)
	if resp, body := sendForm(t, c, site.URL, w); resp.StatusCode != http.StatusSeeOther || !strings.Contains(resp.Header.Get("Location"), "cleared=1") {
		t.Fatalf("Use it: %d %s\n%s", resp.StatusCode, resp.Header.Get("Location"), body)
	}
	if st, _ := app.Settings.Get("acme/app"); st.QuestionLabel != "" {
		t.Fatalf("question label %q", st.QuestionLabel)
	}
}

// Each part's "Use the defaults" says what isn't saved yet in the other
// part stays on the page.
func TestRulesDefaultsSayWhatStays(t *testing.T) {
	t.Parallel()

	site, app := settingsSite(t)
	c := noFollow()
	if _, _, err := app.Settings.Update("acme/app", func(st *settings.Settings) {
		p, _ := mergerule.Preset("people_approve")
		st.Merge, st.ClaimMinutes = &p, 30
	}); err != nil {
		t.Fatal(err)
	}
	_, body := get(t, c, site.URL+"/r/acme/app/rules?open=more")
	if want := "Puts back only these settings. Changes not saved yet under Advanced (reviewer accounts, merge safety…) stay on the page: Save keeps them."; !strings.Contains(body, want) {
		t.Errorf("no %q", want)
	}
	// The rule lines have no "Use the defaults" on Rules any more: they
	// are changed only in Customize (#3225).
	form := body[strings.Index(body, `id="rules-form"`):]
	form = form[:strings.Index(form, "</form>")]
	if strings.Contains(body, "Puts back only the rule lines.") || strings.Contains(form, `value="reset"`) {
		t.Error("Rules still offers the rule lines' Use the defaults")
	}
}

// The hand-out part's "Use the defaults" keeps the rule lines changed on
// the page and not saved yet: the page comes back with them, still not
// saved, and only the hand-out settings are cleared.
func TestRulesHandoutDefaultsKeepRuleLines(t *testing.T) {
	t.Parallel()

	site, app := settingsSite(t)
	c := noFollow()
	customRules(t, app)
	saved, _ := app.Settings.Get("acme/app")
	v := openRules(t, c, site.URL)
	v.Set("action", "reset")
	sendLines(t, app, v)
	v.Set("default_then", mergerule.People)
	v.Set("default_people", "3")
	resp, body := sendForm(t, c, site.URL, v)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "This repository uses the defaults again.") ||
		!strings.Contains(body, "Not saved yet: Save is at the bottom of the page.") {
		t.Fatalf("%d %s\n%s", resp.StatusCode, resp.Header.Get("Location"), body)
	}
	st, _ := app.Settings.Get("acme/app")
	if st.ClaimMinutes == 30 {
		t.Fatalf("hand-out settings not cleared: claim minutes %d", st.ClaimMinutes)
	}
	if st.Merge == nil || !reflect.DeepEqual(*st.Merge, *saved.Merge) {
		t.Fatalf("the unsaved rule lines were saved: %+v", st.Merge)
	}

	// Nothing changed in the rule lines: back to the page as before.
	customRules(t, app)
	v = openRules(t, c, site.URL)
	v.Set("action", "reset")
	if resp, body := sendForm(t, c, site.URL, v); resp.StatusCode != http.StatusSeeOther || !strings.Contains(resp.Header.Get("Location"), "cleared=1") {
		t.Fatalf("unchanged: %d %s\n%s", resp.StatusCode, resp.Header.Get("Location"), body)
	}
}

// The rule lines' "Use the defaults" keeps the hand-out settings changed on
// the page and not saved yet: the page comes back with them, still not
// saved, and only the rule lines are reset (after "Looser:" and "Use it"
// when the defaults are looser).
func TestRulesDefaultsKeepHandout(t *testing.T) {
	t.Parallel()

	site, app := settingsSite(t)
	c := noFollow()
	customRules(t, app)
	v := openRules(t, c, site.URL)
	v.Set("action", "reset")
	v.Set("claim_minutes", "45")
	resp, body := sendMergeConfirmed(t, c, site.URL, v)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "Saved. The next question from an agent uses these rules.") {
		t.Fatalf("%d %s\n%s", resp.StatusCode, resp.Header.Get("Location"), body)
	}
	if got := pageForm(t, body).Get("claim_minutes"); got != "45" {
		t.Fatalf("the hand-out change was dropped: claim_minutes %q", got)
	}
	st, _ := app.Settings.Get("acme/app")
	if st.Merge != nil {
		t.Fatalf("rule lines not reset: %+v", st.Merge)
	}
	if st.ClaimMinutes != 30 {
		t.Fatalf("the unsaved hand-out change was saved: claim minutes %d", st.ClaimMinutes)
	}

	// Nothing changed under "How work is handed out": back to the page as
	// before.
	customRules(t, app)
	v = openRules(t, c, site.URL)
	v.Set("action", "reset")
	if resp, body := sendMergeConfirmed(t, c, site.URL, v); resp.StatusCode != http.StatusSeeOther || !strings.Contains(resp.Header.Get("Location"), "saved=rules") {
		t.Fatalf("unchanged: %d %s\n%s", resp.StatusCode, resp.Header.Get("Location"), body)
	}
}

// A post whose lines are the saved ones under a preset's name keeps the
// rules and saves only the name; a name that isn't a preset is never
// saved.
func TestRulesSavePresetName(t *testing.T) {
	t.Parallel()

	site, app := settingsSite(t)
	c := noFollow()
	p, _ := mergerule.Preset("people_approve")
	p.Preset = ""
	if _, _, err := app.Settings.Update("acme/app", func(st *settings.Settings) { st.Merge = &p }); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ sent, want string }{{"made-up", ""}, {"people_approve", "people_approve"}} {
		v := openRules(t, c, site.URL)
		sendLines(t, app, v) // the lines as saved, with a preset's name
		v.Set("preset", tc.sent)
		resp, body := sendForm(t, c, site.URL, v)
		if resp.StatusCode != http.StatusSeeOther || !strings.Contains(resp.Header.Get("Location"), "unchanged=1") {
			t.Fatalf("%s: %d %s\n%s", tc.sent, resp.StatusCode, resp.Header.Get("Location"), body)
		}
		st, _ := app.Settings.Get("acme/app")
		if st.Merge == nil || st.Merge.Preset != tc.want || !sameRules(*st.Merge, p) {
			t.Fatalf("%s: saved %+v", tc.sent, st.Merge)
		}
	}
}

// The preview the rule lines post on each change sends only the rule
// lines: every hand-out field that joins #rules-form is left out.
func TestRulesPreviewOnlyRuleFields(t *testing.T) {
	t.Parallel()

	site, _ := settingsSite(t)
	_, body := get(t, noFollow(), site.URL+"/r/acme/app/rules?open=more")
	m := regexp.MustCompile(`id="rules-form"[^>]*hx-params="not ([^"]*)"`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("the preview sends every field:\n%s", body)
	}
	left := map[string]bool{}
	for _, n := range strings.Split(m[1], ",") {
		left[n] = true
	}
	i := strings.Index(body, `id="handout-fields"`)
	if i < 0 {
		t.Fatal("no hand-out fields")
	}
	for _, f := range regexp.MustCompile(`<(?:input|select|textarea)\b[^>]*>`).FindAllString(body[i:], -1) {
		if !strings.Contains(f, `form="rules-form"`) {
			continue
		}
		n := regexp.MustCompile(`name="([^"]*)"`).FindStringSubmatch(f)
		if n != nil && !left[n[1]] {
			t.Errorf("the preview sends hand-out field %q", n[1])
		}
	}
	for _, rule := range []string{"n", "v", "default_then", "max_per_hour"} {
		if left[rule] {
			t.Errorf("the preview leaves out rule field %q", rule)
		}
	}
}
