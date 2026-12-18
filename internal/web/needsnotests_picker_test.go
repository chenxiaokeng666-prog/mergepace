package web

import (
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/levels"
	"github.com/mergepace/mergepace/internal/mergerule"
	"github.com/mergepace/mergepace/internal/settings"
)

// Rules › More › "Needs no tests" (#3913): folders picked from the tree,
// "Looser:" first when adding, saved at once with Undo when removing.

// noTestsTree is a repository tree with a folder that may need no tests
// (docs/), one deeper (docs/guide/api/), and one holding risky files
// (.github/).
func noTestsTree() *pickerFake {
	return &pickerFake{head: "h1", paths: []string{"docs/a.md", "docs/guide/api/b.md", ".github/workflows/ci.yml", "web/app.ts"}}
}

// noTestsFold is the "Needs no tests" fold of page.
func noTestsFold(t *testing.T, page string) string {
	t.Helper()
	i := strings.Index(page, `id="more-no-tests"`)
	if i < 0 {
		t.Fatalf("no Needs no tests fold:\n%s", page)
	}
	j := strings.Index(page[i:], "</details>\n")
	if j < 0 {
		t.Fatalf("the fold doesn't end:\n%s", page[i:])
	}
	// The fold holds one <details> of its own ("Type a folder").
	k := strings.Index(page[i+j+1:], "</details>\n")
	return page[i : i+j+1+k]
}

// noTestsSend posts a "Needs no tests" action with patterns, from the Rules
// page as it is now.
func noTestsSend(t *testing.T, c *http.Client, site, action string, extra url.Values, patterns ...string) (*http.Response, string) {
	t.Helper()
	v := url.Values{"action": {action}, "v": {rulesVersionOn(t, getPageWith(t, c, site))}, "pattern": patterns}
	for k, x := range extra {
		v[k] = x
	}
	return sendMerge(t, c, site, v)
}

// getPageWith is the Rules page as client c sees it now.
func getPageWith(t *testing.T, c *http.Client, site string) string {
	t.Helper()
	_, b := get(t, c, site+"/r/acme/app/rules?open=more")
	return b
}

var noTestsConfirm = regexp.MustCompile(`id="no-tests-looser"(?s:.*?)name="confirm" value="([^"]*)"`)

func noTestsSaved(app *Server) []string {
	if p := savedMerge(app); p != nil {
		return p.NeedsNoTests
	}
	return nil
}

// The picker lists the repository's folders; a folder holding risky files
// can't be ticked and says why; adding one asks "Looser:" first (the "no
// tests" line first) and saves only after "Use it".
func TestNoTestsPickerAddAsksFirst(t *testing.T) {
	t.Parallel()

	srv, app, _ := mergeSite(t)
	app.pickerHost = noTestsTree()
	c := noFollow()
	_, page := get(t, c, srv.URL+"/r/acme/app/rules?open=no-tests")
	fold := noTestsFold(t, page)
	for _, want := range []string{
		`id="more-no-tests" open>`,
		"None: every change needs tests",
		`<input type="checkbox" name="pattern" value="docs/**"> docs/</label>`,
		`<input type="checkbox" disabled> .github/ <span class="hint">&#34;.github/**&#34; also matches files that need a review (.github/**).</span>`,
		`name="action" value="no_tests_add"`,
	} {
		if !strings.Contains(fold, want) {
			t.Fatalf("missing %q:\n%s", want, fold)
		}
	}
	// The default server minimum lists no folder: the page says the list
	// changes nothing yet, never more than the code does.
	if !strings.Contains(fold, "This server&#39;s minimum lets no folder merge without tests, so this list changes nothing") {
		t.Fatalf("no note on the server's minimum:\n%s", fold)
	}
	if strings.Contains(fold, `value=".github/**"`) || strings.Contains(fold, "Any README") {
		t.Fatalf("a refused folder can be ticked:\n%s", fold)
	}

	resp, b := noTestsSend(t, c, srv.URL, noTestsAdd, nil, "docs/**")
	fold = noTestsFold(t, b)
	m := noTestsConfirm.FindStringSubmatch(fold)
	if resp.StatusCode != http.StatusConflict || m == nil ||
		!strings.Contains(fold, "Nothing is saved yet. This change is looser:<br><strong>Looser: changes in these paths may merge with no tests: docs/**.</strong>") ||
		!strings.Contains(fold, `<input type="hidden" name="pattern" value="docs/**">`) || !strings.Contains(fold, ">Use it</button>") {
		t.Fatalf("add: %d\n%s", resp.StatusCode, fold)
	}
	if got := noTestsSaved(app); got != nil {
		t.Fatalf("saved before Use it: %v", got)
	}
	// "Use it" with other lines than those shown saves nothing.
	if resp, _ := noTestsSend(t, c, srv.URL, noTestsAdd, url.Values{"confirm": {"Looser: something else."}}, "docs/**"); resp.StatusCode != http.StatusConflict || noTestsSaved(app) != nil {
		t.Fatalf("wrong confirm: %d %v", resp.StatusCode, noTestsSaved(app))
	}
	resp, _ = noTestsSend(t, c, srv.URL, noTestsAdd, url.Values{"confirm": {html.UnescapeString(m[1])}}, "docs/**")
	if resp.StatusCode != http.StatusSeeOther || !strings.HasPrefix(resp.Header.Get("Location"), "/r/acme/app/rules?saved=no_tests&open=no-tests") {
		t.Fatalf("Use it: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	if got := noTestsSaved(app); !slices.Equal(got, []string{"docs/**"}) {
		t.Fatalf("saved %v", got)
	}
	// The rest of the rules are the ones in force before.
	if got, want := savedMerge(app), app.Settings.Base.Merge; !sameRules(withNoTests(*got, nil), want) {
		t.Fatalf("the rules changed besides the list:\n%+v\nwant %+v", *got, want)
	}
	_, page = get(t, c, srv.URL+resp.Header.Get("Location"))
	fold = noTestsFold(t, page)
	if !strings.Contains(fold, "<strong>Needs no tests</strong> <span class=\"hint\">docs/</span>") ||
		!strings.Contains(fold, `<input type="checkbox" checked disabled> docs/ <span class="hint">(added)</span>`) ||
		!strings.Contains(fold, `name="action" value="no_tests_remove"`) || !strings.Contains(page, "Saved: Needs no tests: docs/") {
		t.Fatalf("after Use it:\n%s", fold)
	}
}

func withNoTests(p mergerule.Policy, list []string) mergerule.Policy {
	p.NeedsNoTests = list
	return p
}

// A folder that reaches risky files is refused with its reason, ticked or
// typed, and nothing is saved, "Use it" or not.
func TestNoTestsPickerRefusesRiskyFolders(t *testing.T) {
	t.Parallel()

	srv, app, _ := mergeSite(t)
	app.pickerHost = noTestsTree()
	c := noFollow()
	for _, tc := range []struct {
		name  string
		extra url.Values
		pats  []string
		want  string
	}{
		{"ticked", nil, []string{".github/**"}, "Nothing was saved. Needs no tests: &#34;.github/**&#34; also matches files that need a review (.github/**)"},
		{"with a good one", url.Values{"confirm": {"1"}}, []string{"docs/**", ".github/**"}, "Nothing was saved. Needs no tests: &#34;.github/**&#34;"},
		{"typed everything", url.Values{"pattern_typed": {"**"}}, nil, "Nothing was saved. Needs no tests: &#34;**&#34; also matches files that need a review"},
		{"typed markdown", url.Values{"pattern_typed": {"*.md"}}, nil, "Needs no tests: &#34;*.md&#34; also matches files that need a review (AGENTS.md)"},
		{"nothing picked", nil, nil, "Nothing was saved: pick a folder first."},
	} {
		resp, b := noTestsSend(t, c, srv.URL, noTestsAdd, tc.extra, tc.pats...)
		if fold := noTestsFold(t, b); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(fold, tc.want) || !strings.Contains(fold, `id="more-no-tests" open`) {
			t.Errorf("%s: %d\n%s", tc.name, resp.StatusCode, fold)
		}
		if got := noTestsSaved(app); got != nil {
			t.Fatalf("%s: saved %v", tc.name, got)
		}
	}
}

// A typed folder name means the folder: "docs" and "docs/" are docs/**.
func TestNoTestsPickedTyped(t *testing.T) {
	t.Parallel()

	for typed, want := range map[string]string{"docs": "docs/**", "docs/guide/": "docs/guide/**", "docs/guide": "docs/guide/**", "docs/*.md": "docs/*.md", "docs/README.md": "docs/README.md", "  ": ""} {
		r, _ := http.NewRequest(http.MethodPost, "/", strings.NewReader(url.Values{"pattern_typed": {typed}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.ParseForm()
		got := noTestsPicked(r)
		if (want == "" && len(got) != 0) || (want != "" && !slices.Equal(got, []string{want})) {
			t.Errorf("%q: got %v, want %q", typed, got, want)
		}
	}
}

// Removing a folder is stricter: saved at once, and the Saved line offers
// Undo, which puts the folder back after "Looser:" (it loosens).
func TestNoTestsRemoveSavesWithUndo(t *testing.T) {
	t.Parallel()

	srv, app, _, hl, c := undoSite(t)
	app.pickerHost = noTestsTree()
	_, page := get(t, c, srv.URL+"/r/acme/app/rules?open=more")
	m := noTestsConfirm.FindStringSubmatch(func() string {
		_, b := noTestsSend(t, c, srv.URL, noTestsAdd, nil, "docs/**", "web/**")
		return b
	}())
	if m == nil {
		t.Fatalf("no Looser: question:\n%s", page)
	}
	if resp, _ := noTestsSend(t, c, srv.URL, noTestsAdd, url.Values{"confirm": {html.UnescapeString(m[1])}}, "docs/**", "web/**"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("add: %d", resp.StatusCode)
	}
	saved := func() []string {
		p, _ := hl.fakeLevels.repo.Level.Settings[levels.Merge].Value.(mergerule.Policy)
		return p.NeedsNoTests
	}
	if !slices.Equal(saved(), []string{"docs/**", "web/**"}) {
		t.Fatalf("saved %v", saved())
	}
	saves := len(hl.savesMade())
	resp, _ := noTestsSend(t, c, srv.URL, noTestsRemove, nil, "web/**")
	loc := resp.Header.Get("Location")
	if resp.StatusCode != http.StatusSeeOther || !strings.Contains(loc, "saved=no_tests") || !strings.Contains(loc, "changed=merge") {
		t.Fatalf("remove: %d %s", resp.StatusCode, loc)
	}
	if !slices.Equal(saved(), []string{"docs/**"}) || len(hl.savesMade()) != saves+1 {
		t.Fatalf("after remove: %v, %d saves", saved(), len(hl.savesMade())-saves)
	}
	_, page = get(t, c, srv.URL+loc)
	if !strings.Contains(page, "Saved: Needs no tests: docs/, web/ → docs/") {
		t.Fatalf("no Saved line:\n%s", page)
	}
	f := undoFields(page)
	if f.Get("setting") != "merge" {
		t.Fatalf("no Undo: %v", f)
	}
	// Undo adds web/ back: looser, so it asks first.
	code, loc := undoPost(t, c, srv.URL, "/r/acme/app/rules/undo", f)
	_, page = get(t, c, srv.URL+loc)
	if code != http.StatusSeeOther || !strings.Contains(page, "Looser: changes in these paths may merge with no tests: web/** (from this repository).") || !slices.Equal(saved(), []string{"docs/**"}) {
		t.Fatalf("undo: %d %s saved %v\n%s", code, loc, saved(), page)
	}
	if code, _ := undoPost(t, c, srv.URL, "/r/acme/app/rules/undo", undoFields(page)); code != http.StatusSeeOther || !slices.Equal(saved(), []string{"docs/**", "web/**"}) {
		t.Fatalf("Use it: %d saved %v", code, saved())
	}
}

// Only the repository's admins change the list (with sign-in on): anyone
// else sees it without the picker, and a post saves nothing.
func TestNoTestsAdminsOnly(t *testing.T) {
	t.Parallel()

	srv, app, h, c := signedInMergeSite(t)
	app.pickerHost = noTestsTree()
	saveLines(t, app, withNoTests(app.Settings.Base.Merge, []string{"docs/**"}))
	h.octo = "write"
	_, page := get(t, c, srv.URL+"/r/acme/app/rules?open="+noTestsJump)
	fold := noTestsFold(t, page)
	if !strings.Contains(fold, "<code>docs/</code>") || strings.Contains(fold, `id="no-tests-add"`) || strings.Contains(fold, "no_tests_remove") ||
		!strings.Contains(fold, "Only the repository's admins can change this.") {
		t.Fatalf("non-admin fold:\n%s", fold)
	}
	for _, action := range []string{noTestsAdd, noTestsRemove} {
		v := url.Values{"action": {action}, "v": {rulesVersionOn(t, page)}, "pattern": {"web/**", "docs/**"}, "confirm": {"Looser: changes in these paths may merge with no tests: web/** (from this repository)."}}
		if resp, _ := sendMerge(t, c, srv.URL, v); resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s by a non-admin: %d", action, resp.StatusCode)
		}
		if got := noTestsSaved(app); !slices.Equal(got, []string{"docs/**"}) {
			t.Fatalf("%s by a non-admin saved %v", action, got)
		}
	}
}

// A save from a page shown before the rules changed saves nothing.
func TestNoTestsStaleVersion(t *testing.T) {
	t.Parallel()

	srv, app, _ := mergeSite(t)
	c := noFollow()
	old := rulesVersionOn(t, getPage(t, srv.URL))
	saveLines(t, app, withNoTests(app.Settings.Base.Merge, []string{"docs/**"}))
	resp, b := sendMerge(t, c, srv.URL, url.Values{"action": {noTestsRemove}, "v": {old}, "pattern": {"docs/**"}})
	if resp.StatusCode != http.StatusConflict || !strings.Contains(noTestsFold(t, b), "these rules changed since you opened the page") {
		t.Fatalf("stale: %d\n%s", resp.StatusCode, noTestsFold(t, b))
	}
	if got := noTestsSaved(app); !slices.Equal(got, []string{"docs/**"}) {
		t.Fatalf("stale save saved %v", got)
	}
}

// Saving any answer, the Rules page's own Save and Customize keep the saved
// "Needs no tests" patterns: none of them shows the list, so none may drop
// it.
func TestNoTestsKeptBySaves(t *testing.T) {
	t.Parallel()

	keep := []string{"docs/**"}
	check := func(t *testing.T, app *Server, what string) {
		t.Helper()
		if got := noTestsSaved(app); !slices.Equal(got, keep) {
			t.Fatalf("%s dropped Needs no tests: %v", what, got)
		}
	}
	t.Run("answer", func(t *testing.T) {
		t.Parallel()
		srv, app, _ := mergeSite(t)
		saveLines(t, app, withNoTests(mustPreset(t, "only_docs"), keep))
		if resp, _ := pick(t, srv.URL, "people_approve", rulesVersionOn(t, getPage(t, srv.URL))); resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("pick: %d", resp.StatusCode)
		}
		check(t, app, "a stricter answer")
		if resp, _ := pick(t, srv.URL, "tests_pass", rulesVersionOn(t, getPage(t, srv.URL)), "confirm", "1"); resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("looser pick: %d", resp.StatusCode)
		}
		check(t, app, "a looser answer")
	})
	t.Run("answer from the server's rules", func(t *testing.T) {
		t.Parallel()
		srv, app, _ := mergeSite(t)
		cfg := app.Settings.Base
		cfg.Merge.NeedsNoTests = keep
		app.Settings = &settings.Store{Base: cfg}
		if resp, _ := pick(t, srv.URL, "people_approve", rulesVersionOn(t, getPage(t, srv.URL))); resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("pick: %d", resp.StatusCode)
		}
		check(t, app, "an answer over the server's rules")
	})
	t.Run("rules page save", func(t *testing.T) {
		t.Parallel()
		srv, app, _ := mergeSite(t)
		saveLines(t, app, withNoTests(mustPreset(t, "only_docs"), keep))
		v := url.Values{"action": {"save"}, "v": {rulesVersionOn(t, getPage(t, srv.URL))}, "agent_checks": {"1"}}
		if resp, b := sendMergeConfirmed(t, noFollow(), srv.URL, v); resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("save: %d\n%s", resp.StatusCode, advancedPart(t, b))
		}
		if p := savedMerge(app); p == nil || !p.AgentChecks {
			t.Fatalf("not saved: %+v", p)
		}
		check(t, app, "the Rules page's Save")
	})
	t.Run("rule lines save", func(t *testing.T) {
		t.Parallel()
		srv, app, _ := mergeSite(t)
		saveLines(t, app, withNoTests(mustPreset(t, "only_docs"), keep))
		f := rulesLines(mustPreset(t, "people_approve"))
		f.Set("action", "save")
		f.Set("v", rulesVersionOn(t, getPage(t, srv.URL)))
		if resp, b := sendMergeConfirmed(t, noFollow(), srv.URL, f); resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("save: %d\n%s", resp.StatusCode, advancedPart(t, b))
		}
		check(t, app, "saving rule lines")
	})
	t.Run("customize", func(t *testing.T) {
		t.Parallel()
		srv, app, _ := mergeSite(t)
		app.pickerHost = noTestsTree()
		saveLines(t, app, withNoTests(riskyRules([]string{mergerule.RiskyMarker}), keep))
		c := noFollow()
		v := customizeFields(t, customizePage(t, c, srv.URL))
		v.Add("r2_touches", "web/**")
		if resp, b := postCustomize(t, c, srv.URL, v, "save"); resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("save: %d\n%s", resp.StatusCode, b)
		}
		if got := savedMerge(app).Rules[1].When.Touches; !slices.Contains(got, "web/**") {
			t.Fatalf("Customize saved nothing: %v", got)
		}
		check(t, app, "Customize")
	})
}

// A server minimum that lists folders is named: only those can need no
// tests.
func TestNoTestsFloorNote(t *testing.T) {
	t.Parallel()

	srv, app, _ := mergeSite(t)
	app.Config.Lock.Merge.Floor.NeedsNoTests = []string{"docs/**", "assets/**"}
	_, floorPage := get(t, noFollow(), srv.URL+"/r/acme/app/rules?open="+noTestsJump)
	if fold := noTestsFold(t, floorPage); !strings.Contains(fold, "This server&#39;s minimum allows only these folders: docs/, assets/. Changes elsewhere still need tests.") {
		t.Fatalf("no note:\n%s", fold)
	}
	app.Config.Lock.Merge.Mode = config.LockOpen
	if fold := noTestsFold(t, getPage(t, srv.URL)); strings.Contains(fold, "minimum") {
		t.Fatalf("a note without a minimum:\n%s", fold)
	}
}

// With script, each press swaps the Rules body: the "Looser:" question and
// the page after "Use it" come back as 200 with the fold open, never a
// reload or a dropped answer.
func TestNoTestsWithScript(t *testing.T) {
	t.Parallel()

	srv, app, _ := mergeSite(t)
	app.pickerHost = noTestsTree()
	c := noFollow()
	hx := func(v url.Values) (*http.Response, string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/r/acme/app/settings/merge", strings.NewReader(v.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", srv.URL)
		req.Header.Set("HX-Request", "true")
		req.Header.Set("HX-Target", rulesBodyID)
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b := new(strings.Builder)
		_, _ = io.Copy(b, resp.Body)
		return resp, b.String()
	}
	v := url.Values{"action": {noTestsAdd}, "v": {rulesVersionOn(t, getPage(t, srv.URL))}, "pattern": {"docs/**"}}
	resp, b := hx(v)
	m := noTestsConfirm.FindStringSubmatch(b)
	if resp.StatusCode != http.StatusOK || m == nil || !strings.Contains(b, `id="rules-body"`) || noTestsSaved(app) != nil {
		t.Fatalf("add: %d saved %v\n%s", resp.StatusCode, noTestsSaved(app), b)
	}
	v.Set("confirm", html.UnescapeString(m[1]))
	resp, b = hx(v)
	if resp.StatusCode != http.StatusOK || !strings.Contains(noTestsFold(t, b), `id="more-no-tests" open`) || !strings.Contains(b, "Saved: Needs no tests: docs/") {
		t.Fatalf("Use it: %d\n%s", resp.StatusCode, b)
	}
	if got := noTestsSaved(app); !slices.Equal(got, []string{"docs/**"}) {
		t.Fatalf("saved %v", got)
	}
}

// Folders are compared exactly, as git paths are case-sensitive: Docs/** is
// not docs/**, so adding it while docs/** is listed adds it, and removing
// docs/** leaves it.
func TestNoTestsFoldersCaseSensitive(t *testing.T) {
	t.Parallel()

	srv, app, _ := mergeSite(t)
	app.pickerHost = &pickerFake{head: "h1", paths: []string{"docs/a.md", "Docs/b.md"}}
	c := noFollow()
	get(t, c, srv.URL+"/r/acme/app/rules?open=no-tests")
	add := func(p string) {
		t.Helper()
		r0, b := noTestsSend(t, c, srv.URL, noTestsAdd, nil, p)
		if r0.StatusCode == http.StatusSeeOther && !strings.Contains(r0.Header.Get("Location"), "unchanged") {
			return // saved without a question
		}
		m := noTestsConfirm.FindStringSubmatch(noTestsFold(t, b))
		if m == nil {
			t.Fatalf("adding %s: no Looser: question:\n%s", p, b)
		}
		resp, _ := noTestsSend(t, c, srv.URL, noTestsAdd, url.Values{"confirm": {html.UnescapeString(m[1])}}, p)
		if resp.StatusCode != http.StatusSeeOther || strings.Contains(resp.Header.Get("Location"), "unchanged") {
			t.Fatalf("adding %s: %d %s", p, resp.StatusCode, resp.Header.Get("Location"))
		}
	}
	add("docs/**")
	add("Docs/**")
	if got := noTestsSaved(app); !slices.Equal(got, []string{"docs/**", "Docs/**"}) {
		t.Fatalf("saved %v", got)
	}
	resp, _ := noTestsSend(t, c, srv.URL, noTestsRemove, nil, "docs/**")
	if resp.StatusCode != http.StatusSeeOther || strings.Contains(resp.Header.Get("Location"), "unchanged") {
		t.Fatalf("remove: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	if got := noTestsSaved(app); !slices.Equal(got, []string{"Docs/**"}) {
		t.Fatalf("after remove: %v", got)
	}
}
