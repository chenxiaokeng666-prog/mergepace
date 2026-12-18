package web

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/mergerule"
)

// After a pick on Change who may merge, Rules' rule lines (Advanced) carry
// the version the pick just saved, so their Save is checked against it.
func TestAnswersRefreshAdvanced(t *testing.T) {
	t.Parallel()

	srv, app, _ := mergeSite(t)
	b := getPage(t, srv.URL)
	v := rulesVersionOn(t, b)
	if !strings.Contains(b, `id="rules-form"`) || !strings.Contains(advancedPart(t, b), `name="v" value="`+v+`"`) {
		t.Fatalf("the rule lines don't carry the version %s:\n%s", v, b)
	}
	if resp, _ := pick(t, srv.URL, "people_approve", v); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("pick: %d", resp.StatusCode)
	}
	_, b = get(t, noFollow(), srv.URL+"/r/acme/app/rules?saved=answer")
	nv := rulesVersionOn(t, b)
	adv := advancedPart(t, b)
	if nv == v || !strings.Contains(adv, `name="v" value="`+nv+`"`) {
		t.Fatalf("Advanced after the pick (version %s):\n%s", nv, adv)
	}
	if got := savedMerge(app); got == nil || got.Preset != "people_approve" {
		t.Fatalf("saved %+v", got)
	}
}

// advancedPart is the "Advanced" section of page, the part a pick swaps in.
func advancedPart(t *testing.T, page string) string {
	t.Helper()
	i := strings.Index(page, `id="advanced"`)
	if i < 0 {
		t.Fatalf("no Advanced:\n%s", page)
	}
	return page[i:]
}

// rulesLines are the rule lines' form fields for p, as the Advanced form
// posts them.
func rulesLines(p mergerule.Policy) url.Values {
	f := url.Values{"n": {strconv.Itoa(len(p.Rules))}}
	set := func(pre string, o mergerule.Outcome) {
		f.Set(pre+"then", o.Kind)
		if o.People > 0 {
			f.Set(pre+"people", strconv.Itoa(o.People))
		}
		if o.Reviewers > 0 {
			f.Set(pre+"reviewers", strconv.Itoa(o.Reviewers))
		}
	}
	for i, r := range p.Rules {
		pre := "r" + strconv.Itoa(i+1) + "_"
		f.Set(pre+"name", r.Name)
		f.Set(pre+"touches", strings.Join(r.When.Touches, "\n"))
		f.Set(pre+"only", strings.Join(r.When.OnlyIn, "\n"))
		f.Set(pre+"labels", strings.Join(r.When.Labels, ", "))
		if r.When.MaxLines > 0 {
			f.Set(pre+"lines", strconv.Itoa(r.When.MaxLines))
		}
		if r.When.MaxFiles > 0 {
			f.Set(pre+"files", strconv.Itoa(r.When.MaxFiles))
		}
		f.Set(pre+"ci", r.When.CI)
		f.Set(pre+"alerts", r.When.Alerts)
		f.Set(pre+"by", r.When.OpenedBy)
		if r.When.OutsidePaths {
			f.Set(pre+"outside", "1")
		}
		set(pre, r.Then)
	}
	set("default_", p.Default)
	return f
}

// Saving the rule lines under Advanced from a page shown before the rules
// changed (here: an answer picked since, in this tab with script or in
// another) saves nothing, so it can't quietly undo the pick; "Use the
// defaults" too. From an up-to-date page it saves.
func TestAdvancedSaveStaleVersion(t *testing.T) {
	t.Parallel()

	srv, app, _ := mergeSite(t)
	_, b := get(t, noFollow(), srv.URL+"/r/acme/app/rules?open=more")
	old := rulesVersionOn(t, b)
	if resp, _ := pick(t, srv.URL, "tests_pass", old, "confirm", "1"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("Use it: %d", resp.StatusCode)
	}
	if resp, _ := pick(t, srv.URL, "people_approve", rulesVersionOn(t, getPage(t, srv.URL))); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("stricter pick: %d", resp.StatusCode)
	}
	want := mustPreset(t, "people_approve")

	// The lines the page showed before: "tests pass", looser.
	f := rulesLines(mustPreset(t, "tests_pass"))
	f.Set("action", "save")
	f.Set("v", old)
	resp, b := sendMerge(t, noFollow(), srv.URL, f)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(b, "Nothing was saved: these rules changed since you opened the page.") ||
		rulesVersionOn(t, b) == old || !strings.Contains(b, `id="advanced"`) {
		t.Fatalf("stale save: %d\n%s", resp.StatusCode, b)
	}
	if got := savedMerge(app); got == nil || !sameRules(*got, want) {
		t.Fatalf("stale save saved %+v", got)
	}
	// Changing the lines on the page (Add) keeps the version it was shown
	// with, so the Save after it is still checked against it.
	f.Set("action", "add")
	_, b = sendMerge(t, noFollow(), srv.URL, f)
	if !strings.Contains(advancedPart(t, b), `name="v" value="`+old+`"`) {
		t.Fatalf("Add dropped the version:\n%s", advancedPart(t, b))
	}
	if resp, _ := sendMerge(t, noFollow(), srv.URL, url.Values{"action": {"reset"}, "v": {old}}); resp.StatusCode != http.StatusConflict {
		t.Fatalf("stale reset: %d", resp.StatusCode)
	}
	if got := savedMerge(app); got == nil || !sameRules(*got, want) {
		t.Fatalf("stale reset saved %+v", got)
	}

	// From the page as it is now, the same lines save.
	f.Set("action", "save")
	f.Set("v", rulesVersionOn(t, getPage(t, srv.URL)))
	if resp, b := sendMergeConfirmed(t, noFollow(), srv.URL, f); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("save: %d\n%s", resp.StatusCode, b)
	}
	if got := savedMerge(app); got == nil || !sameRules(*got, mustPreset(t, "tests_pass")) {
		t.Fatalf("save saved %+v", got)
	}
}

// changePage is Change who may merge as it is now.
func changePage(t *testing.T, site string) string {
	t.Helper()
	_, b := get(t, noFollow(), site+"/r/acme/app/rules/merge")
	return b
}

// getPlainPage is the Rules page as a plain load answers it: More's contents
// aren't in it until it is opened (#6056).
func getPlainPage(t *testing.T, site string) string {
	t.Helper()
	_, b := get(t, noFollow(), site+"/r/acme/app/rules")
	return b
}

// getPage is the Rules page as it is now.
func getPage(t *testing.T, site string) string {
	t.Helper()
	_, b := get(t, noFollow(), site+"/r/acme/app/rules?open=more")
	return b
}

// Saving the rule lines under Advanced goes through the same "Looser:" check
// as Customize (mergerule.ChangesLines): dropping the tests line saves
// nothing until "Use it" sends those lines back; a stricter save saves at
// once (#283).
func TestAdvancedSaveAsksFirstWhenLooser(t *testing.T) {
	t.Parallel()

	srv, app, _ := mergeSite(t)
	c := noFollow()
	v := url.Values{"action": {"save"}, "n": {"0"}, "default_then": {"people"}, "default_people": {"2"}, "v": {rulesVersionOn(t, getPage(t, srv.URL))}}
	resp, b := sendMerge(t, c, srv.URL, v)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(b, "Nothing is saved yet. This change is looser:") ||
		!strings.Contains(b, "Looser: line 1 &#34;Tests not passing&#34;") {
		t.Fatalf("looser Advanced save: %d\n%s", resp.StatusCode, advancedPart(t, b))
	}
	if savedMerge(app) != nil {
		t.Fatal("saved looser lines without Use it")
	}
	if resp, _ := sendMergeConfirmed(t, c, srv.URL, v); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("Use it: %d", resp.StatusCode)
	}
	if got := savedMerge(app); got == nil || len(got.Rules) != 0 || got.Default.People != 2 {
		t.Fatalf("saved %+v", got)
	}
	// Stricter (3 people for everything): saved at once.
	v.Set("default_people", "3")
	v.Set("v", rulesVersionOn(t, getPage(t, srv.URL)))
	if resp, b := sendMerge(t, c, srv.URL, v); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("stricter: %d\n%s", resp.StatusCode, advancedPart(t, b))
	}
}
