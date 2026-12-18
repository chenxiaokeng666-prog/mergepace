package web

import (
	"regexp"
	"strings"
	"testing"
)

// #3352: the Rules page shows merge safety only, in the design's order
// (docs/design/ui, "After launch" > Rules). The page is one column, so a
// phone gets the same order; this reads it from the rendered page.
func TestRulesPageOrder(t *testing.T) {
	t.Parallel()

	srv, _, _ := mergeSite(t)
	page := getPage(t, srv.URL)
	order := []string{
		`id="mode"`,           // What Mergepace does comes first (#5784)
		`id="rule-lines"`,     // What's on now
		`id="merge-actions"`,  // Change who may merge · Advanced rules · Try it
		`id="change-merge"`,   //
		`id="advanced-rules"`, //
		`id="try-it"`,         //
		`id="open-prs"`,       // your open pull requests
		`id="advanced"`,       // Merge safety
		`id="more-settings"`,  // More
	}
	// Recent changes shows only once something was saved: when it does,
	// it sits between Merge safety and More.
	if i := strings.Index(page, `id="recent-changes"`); i >= 0 {
		if i < strings.Index(page, `id="advanced"`) || i > strings.Index(page, `id="more-settings"`) {
			t.Error("Recent changes is not between Merge safety and More")
		}
	}
	// The page's divs are balanced, and the actions row sits after the
	// "What's on now" box closes, not inside it (#3352 review).
	if o, c := strings.Count(page, "<div"), strings.Count(page, "</div>"); o != c {
		t.Errorf("the Rules page has %d <div and %d </div>", o, c)
	}
	lines := page[strings.Index(page, `id="rule-lines"`):]
	lines = lines[:strings.Index(lines, `id="merge-actions"`)]
	if strings.Count(lines, "<div") != strings.Count(lines, "</div>") {
		t.Error("the actions row is inside the What's on now box")
	}
	last := -1
	for _, id := range order {
		i := strings.Index(page, id)
		if i < 0 {
			t.Fatalf("the Rules page has no %s", id)
		}
		if i < last {
			t.Errorf("%s comes before the part the design puts ahead of it", id)
		}
		last = i
	}
}

// The new mode names are on the page, the old ones are not (Words table).
func TestRulesPageModeWords(t *testing.T) {
	t.Parallel()

	srv, _, _ := mergeSite(t)
	page := getPage(t, srv.URL)
	for _, want := range []string{"Agents take tasks and merge", "Agents take tasks, people merge", "Watch only"} {
		if !strings.Contains(page, want) {
			t.Errorf("the Rules page lacks %q", want)
		}
	}
	at := strings.Index(page, `id="mode"`)
	if at < 0 {
		t.Fatal("the Rules page has no id=\"mode\"")
	}
	mode := page[at:]
	mode = mode[:strings.Index(mode, "</section>")]
	for _, old := range []string{"Hand out work", ">Full<", "✓ Full"} {
		if strings.Contains(mode, old) {
			t.Errorf("What Mergepace does still says %q", old)
		}
	}
}

// Each moved section's form posts where it did before the move.
func TestRulesPageFormsPostWhereTheyDid(t *testing.T) {
	t.Parallel()

	srv, _, _ := mergeSite(t)
	page := getPage(t, srv.URL)
	section := func(from, to string) string {
		i := strings.Index(page, from)
		if i < 0 {
			t.Fatalf("no %s", from)
		}
		j := strings.Index(page[i:], to)
		if j < 0 {
			t.Fatalf("no %s after %s", to, from)
		}
		return page[i : i+j]
	}
	action := regexp.MustCompile(`<form[^>]* action="([^"]+)"`)
	has := func(name, part, want string) {
		t.Helper()
		for _, m := range action.FindAllStringSubmatch(part, -1) {
			if m[1] == want {
				return
			}
		}
		t.Errorf("%s: no form posts to %s", name, want)
	}
	// Change who may merge is a page of its own now (#3353), linked here.
	if !strings.Contains(section(`id="change-merge"`, `id="advanced-rules"`), `href="/r/acme/app/rules/merge"`) {
		t.Error("Change who may merge doesn't open its page")
	}
	has("What Mergepace does", section(`id="mode"`, `id="advanced"`), "/r/acme/app/mode")
	has("Merge safety", section(`id="advanced"`, `id="set-for-you"`), "/r/acme/app/settings/merge")
	if !strings.Contains(section(`id="try-it"`, `id="open-prs"`), `method="get" action="/r/acme/app/rules"`) {
		t.Error("Try it no longer asks the Rules page")
	}
}
