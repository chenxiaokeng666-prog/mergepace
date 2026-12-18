package web

import (
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/settings"
)

// The ideas setting (#2648) sits in the planner's part of "How work is
// handed out", ask by default; turning it to decide lists its "Looser:"
// line first and saves nothing until "Use it"; back to ask saves at once.
func TestRulesIdeasSetting(t *testing.T) {
	t.Parallel()

	site, app := settingsSite(t)
	var logs lockedBuffer
	app.Log = slog.New(slog.NewTextHandler(&logs, nil))
	c := noFollow()
	_, body := get(t, c, site.URL+"/r/acme/app/rules?open=more")
	for _, want := range []string{`<input type="radio" name="ideas" value="ask" checked form="rules-form">`,
		`<input type="radio" name="ideas" value="decide" form="rules-form">`} {
		if !strings.Contains(body, want) {
			t.Errorf("no %s", want)
		}
	}
	if planner, ideas, end := strings.Index(body, `<fieldset class="card settings" id="planner"`), strings.Index(body, `<fieldset id="ideas">`),
		strings.Index(body, `<details id="planner-more">`); planner < 0 || ideas < planner || end < ideas {
		t.Error("the ideas choice isn't next to the planner's")
	}
	if v := openRules(t, c, site.URL); v.Get("ideas") != config.IdeasAsk || len(v["ideas"]) != 1 {
		t.Fatalf("the page sends ideas %q", v["ideas"])
	}

	v := openRules(t, c, site.URL)
	v.Set("ideas", config.IdeasDecide)
	resp, body := sendForm(t, c, site.URL, v)
	confirm, action, ok := confirmIn(body)
	if resp.StatusCode != http.StatusConflict || !ok || action != saveAllAction ||
		confirm != "Looser: agents decide which improvements get built" {
		t.Fatalf("decide: %d, Looser: %q\n%s", resp.StatusCode, confirm, body)
	}
	if got := app.Settings.For("acme/app").Apply(app.Settings.Base).IdeasLevel(); got != config.IdeasAsk {
		t.Fatalf("saved before Use it: %q", got)
	}
	w := pageForm(t, body)
	if w.Get("ideas") != config.IdeasDecide {
		t.Fatalf("the confirmation shows %q", w.Get("ideas"))
	}
	w.Set("repo", "acme/app")
	w.Set("action", action)
	if resp, body := sendForm(t, c, site.URL, w); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("Use it: %d\n%s", resp.StatusCode, body)
	}
	if got := app.Settings.For("acme/app").Apply(app.Settings.Base).IdeasLevel(); got != config.IdeasDecide {
		t.Fatalf("after Use it: %q", got)
	}
	if !strings.Contains(logs.String(), "agents decide which improvements get built") || !strings.Contains(logs.String(), `msg="ideas change"`) {
		t.Errorf("turning ideas to decide isn't logged:\n%s", logs.String())
	}
	_, body = get(t, c, site.URL+"/r/acme/app/rules?open=more")
	if !strings.Contains(body, `name="ideas" value="decide" checked`) {
		t.Errorf("the page doesn't show the saved choice:\n%s", body)
	}

	// Back to ask: saved at once, and logged.
	v = openRules(t, c, site.URL)
	v.Set("ideas", config.IdeasAsk)
	if resp, body := sendForm(t, c, site.URL, v); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("ask: %d\n%s", resp.StatusCode, body)
	}
	if got := app.Settings.For("acme/app").Apply(app.Settings.Base).IdeasLevel(); got != config.IdeasAsk {
		t.Fatalf("ask: %q", got)
	}
	if !strings.Contains(logs.String(), "from=decide to=ask") {
		t.Errorf("back to ask isn't logged:\n%s", logs.String())
	}
}

// Ideas values Mergepace can't read are refused and save nothing, whatever
// else the Save carries.
func TestRulesIdeasRefused(t *testing.T) {
	t.Parallel()

	site, app := settingsSite(t)
	c := noFollow()
	for _, value := range []string{"always", "", "yes"} {
		v := openRules(t, c, site.URL)
		v.Set("label", "ready")
		v.Set("ideas", value)
		resp, body := sendForm(t, c, site.URL, v)
		if resp.StatusCode != http.StatusUnprocessableEntity ||
			!strings.Contains(body, "Nothing was saved. In “How work is handed out”: Pick one of the choices for improvement ideas.") {
			t.Errorf("ideas=%q: %d", value, resp.StatusCode)
		}
		if _, ok := app.Settings.Get("acme/app"); ok {
			t.Fatalf("ideas=%q: saved", value)
		}
	}
}

// Only admins change the ideas setting.
func TestRulesIdeasOnlyAdmins(t *testing.T) {
	t.Parallel()

	site, app := connectorApp(t, "write")
	browser, _ := signIn(t, site, "good")
	_, body := get(t, browser, site.URL+"/r/acme/app/rules?open=more")
	if strings.Contains(body, `name="ideas"`) || !strings.Contains(body, "Improvement ideas: <strong>") {
		t.Errorf("the ideas choice isn't text for someone who can't save:\n%s", body)
	}
	v := url.Values{"repo": {"acme/app"}, "action": {saveAllAction}, "label": {"agent-ready"}, "min_agents": {"1"},
		"target_merge_hours": {"2"}, "claim_minutes": {"120"}, "handout": {"1"}, "ideas": {config.IdeasDecide}}
	if resp, _ := sendForm(t, browser, site.URL, v); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("write access: %d", resp.StatusCode)
	}
	if _, ok := app.Settings.Get("acme/app"); ok {
		t.Fatal("saved without admin access")
	}
}

// A repository following the server's ideas setting keeps following it
// when only another field changes; a saved value Mergepace can't read shows
// as ask; "Use the defaults" back to a server that decides lists the
// "Looser:" line first.
func TestRulesIdeasServer(t *testing.T) {
	t.Parallel()

	site, app := settingsSite(t)
	app.Settings.Base.Ideas = config.IdeasDecide
	c := noFollow()
	_, body := get(t, c, site.URL+"/r/acme/app/rules?open=more")
	if !strings.Contains(body, `name="ideas" value="decide" checked`) {
		t.Fatalf("the server's ideas setting isn't shown:\n%s", body)
	}
	v := openRules(t, c, site.URL)
	v.Set("label", "ready")
	if resp, body := sendForm(t, c, site.URL, v); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("save: %d\n%s", resp.StatusCode, body)
	}
	if st, _ := app.Settings.Get("acme/app"); st.Label != "ready" || st.Ideas != "" {
		t.Fatalf("saved %q, ideas %q, want the server's kept unsaved", st.Label, st.Ideas)
	}

	// A saved value Mergepace can't read counts as ask, and shows so.
	if _, _, err := app.Settings.Update("acme/app", func(st *settings.Settings) { st.Ideas = "always" }); err != nil {
		t.Fatal(err)
	}
	if got := app.Settings.For("acme/app").Apply(app.Settings.Base).IdeasLevel(); got != config.IdeasAsk {
		t.Fatalf("unreadable saved: %q, want ask", got)
	}
	_, body = get(t, c, site.URL+"/r/acme/app/rules?open=more")
	if !strings.Contains(body, `name="ideas" value="ask" checked`) || strings.Contains(body, `value="decide" checked`) {
		t.Fatalf("an unreadable saved value doesn't show as ask:\n%s", body)
	}
	v = openRules(t, c, site.URL)
	v.Set("action", "reset")
	resp, body := sendForm(t, c, site.URL, v)
	if confirm, action, ok := confirmIn(body); resp.StatusCode != http.StatusOK || !ok || action != "reset" ||
		!strings.Contains(confirm, "Looser: agents decide which improvements get built") {
		t.Fatalf("no ideas Looser: line: %d %q\n%s", resp.StatusCode, confirm, body)
	}
	if got := app.Settings.For("acme/app").Apply(app.Settings.Base).IdeasLevel(); got != config.IdeasAsk {
		t.Fatalf("cleared before Use it: %q", got)
	}
}
