package web

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"
)

// While the repository's settings are given up, the "Mergepace merges"
// switch on Rules is drawn disabled, as the other controls are; its
// editable look is covered by the rules page tests (#4708).
func TestRulesGivenUpMergeSwitchDisabled(t *testing.T) {
	t.Parallel()

	site, app := settingsSite(t)
	app.rulesWait = time.Minute // the first visit is the whole build: a slow runner must not get the quick fallback page
	fl := heldLevels(app)
	kl := &keptLevels{fakeLevels: fl}
	app.UseLevels(func(context.Context) bool { return true }, func() LevelsStore { return kl })
	c := noFollow()
	sw := regexp.MustCompile(`<button[^>]*aria-label="Mergepace merges"[^>]*>`)
	kl.setKept(givenUpRow(app))
	_, body := get(t, c, site.URL+"/r/acme/app/rules?open=more")
	if b := sw.FindString(body); b == "" || !strings.Contains(b, " disabled") {
		t.Fatalf("given up: switch %q, want it disabled", b)
	}
}

// While the settings are given up, the note is at the top of Rules (above
// the merge rules, once), and "Where tasks come from" is read-only like
// the rest: no switch to press (#4908).
func TestRulesGivenUpNoteOnTopAndTaskSourcesReadOnly(t *testing.T) {
	t.Parallel()

	site, app := settingsSite(t)
	app.rulesWait = time.Minute // the first visit is the whole build: a slow runner must not get the quick fallback page
	kl := &keptLevels{fakeLevels: heldLevels(app)}
	app.UseLevels(func(context.Context) bool { return true }, func() LevelsStore { return kl })
	c := noFollow()
	_, body := get(t, c, site.URL+"/r/acme/app/rules?open="+tasksJump)
	if strings.Contains(body, `id="settings-given-up"`) || !strings.Contains(body, `id="source-github"`) || !strings.Contains(body, `name="source" value="github"`) {
		t.Fatalf("not given up: a note, or no task source switch:\n%s", body)
	}
	kl.setKept(givenUpRow(app))
	app.LevelsChanged()
	_, body = get(t, c, site.URL+"/r/acme/app/rules?open="+tasksJump)
	note, form, handout := strings.Index(body, `id="settings-given-up"`), strings.Index(body, `id="rules-form"`), strings.Index(body, `id="handout"`)
	if note < 0 || form < 0 || handout < 0 || note > form || strings.Count(body, `id="settings-given-up"`) != 1 {
		t.Fatalf("given-up note at %d, merge rules at %d, hand-out at %d; want it once, above the merge rules\n%s", note, form, handout, body)
	}
	if strings.Contains(body, `name="source" value=`) || strings.Contains(body, `value="sources_key"`) {
		t.Errorf("given up: a task source can still be changed:\n%s", body)
	}
	if !strings.Contains(body, "These can&#39;t be changed yet") {
		t.Errorf("given up: where tasks come from doesn't say why:\n%s", body)
	}
}
