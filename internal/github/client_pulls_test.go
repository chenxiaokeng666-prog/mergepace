package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
)

func TestPullsSinceStopsAtCutoff(t *testing.T) {
	since := time.Date(2026, 10, 29, 0, 0, 0, 0, time.UTC)
	calls := 0
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("missing token")
		}
		var out []map[string]any
		// Page 1: 100 pulls, all after the cutoff. Page 2: two after, one before.
		if r.URL.Query().Get("page") == "1" {
			for i := 0; i < 100; i++ {
				out = append(out, map[string]any{"number": 200 - i, "created_at": since.Add(48 * time.Hour).Format(time.RFC3339)})
			}
		} else {
			out = []map[string]any{
				{"number": 100, "created_at": since.Add(time.Hour).Format(time.RFC3339)},
				{"number": 99, "created_at": since.Add(time.Minute).Format(time.RFC3339)},
				{"number": 98, "created_at": since.Add(-time.Hour).Format(time.RFC3339)},
			}
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL, Token: "tok", HTTP: githubtest.HTTP(srv)}
	pulls, err := c.PullsSince(context.Background(), "o", "r", since)
	if err != nil {
		t.Fatal(err)
	}
	if len(pulls) != 102 || calls != 2 {
		t.Fatalf("got %d pulls in %d calls, want 102 in 2", len(pulls), calls)
	}
}

// The list decodes the head and base repositories: a fork's, the
// repository's own, and a deleted fork's (null).
func TestPullsDecodeRepositories(t *testing.T) {
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[
			{"number": 3, "created_at": "2026-11-01T10:00:00Z",
			 "head": {"ref": "claude/x", "sha": "a", "repo": {"full_name": "someone/fork"}},
			 "base": {"ref": "main", "repo": {"full_name": "o/r"}}},
			{"number": 2, "created_at": "2026-11-01T09:00:00Z",
			 "head": {"ref": "claude/y", "sha": "b", "repo": {"full_name": "o/r"}},
			 "base": {"ref": "main", "repo": {"full_name": "o/r"}}},
			{"number": 1, "created_at": "2026-11-01T08:00:00Z",
			 "head": {"ref": "claude/z", "sha": "c", "repo": null},
			 "base": {"ref": "main", "repo": {"full_name": "o/r"}}}
		]`))
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Token: "tok", HTTP: githubtest.HTTP(srv)}
	pulls, err := c.PullsSince(context.Background(), "o", "r", time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(pulls) != 3 {
		t.Fatalf("%d pulls", len(pulls))
	}
	name := func(r *Repo) string {
		if r == nil {
			return "<nil>"
		}
		return r.FullName
	}
	for i, want := range [][2]string{{"someone/fork", "o/r"}, {"o/r", "o/r"}, {"<nil>", "o/r"}} {
		p := pulls[i]
		if got := [2]string{name(p.Head.Repo), name(p.Base.Repo)}; got != want {
			t.Errorf("pull #%d: head, base = %q, want %q", p.Number, got, want)
		}
	}
}

// OpenPulls keeps the issues each description says it closes (not the
// description), who opened each pull request and the repositories of its
// branch and base, so the router can tell a task's own pull request without
// reading any pull request again.
func TestOpenPullsCloses(t *testing.T) {
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"number":3,"user":{"login":"octo"},"labels":[{"name":"needs-answer"},{"name":"bug"}],"head":{"ref":"a","repo":{"full_name":"o/r"}},"base":{"repo":{"full_name":"o/r"}},"body":"Fixes #12 and closes: #4.\nSee acme/app#9. Fixes #12. Doesn't fix #35. Fixes Mergepace:Fix-Main. Part of #20.\n\n## Follow-ups (not blocking)\n- internal/x.go:12 is wrong\n"},`+
			`{"number":5,"user":{"login":"mallory"},"head":{"ref":"main","repo":{"full_name":"mallory/r"}},"base":{"repo":{"full_name":"o/r"}},"body":null}]`)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	pulls, err := c.OpenPulls(context.Background(), "o", "r")
	if err != nil {
		t.Fatal(err)
	}
	if len(pulls) != 2 || pulls[0].Number != 3 || pulls[0].Head.Ref != "a" || pulls[1].Number != 5 {
		t.Fatalf("pulls = %+v", pulls)
	}
	if !reflect.DeepEqual(pulls[0].Closes, []int{12, 4}) || len(pulls[1].Closes) != 0 {
		t.Fatalf("closes = %v, %v; want [12 4], []", pulls[0].Closes, pulls[1].Closes)
	}
	if !reflect.DeepEqual(pulls[0].Fixes, []string{"mergepace:fix-main"}) || len(pulls[1].Fixes) != 0 {
		t.Fatalf("fixes = %v, %v; want [mergepace:fix-main], []", pulls[0].Fixes, pulls[1].Fixes)
	}
	if !reflect.DeepEqual(pulls[0].PartOf, []int{20}) || len(pulls[1].PartOf) != 0 {
		t.Fatalf("part of = %v, %v; want [20], []", pulls[0].PartOf, pulls[1].PartOf)
	}
	// The follow-up items are kept, not the description (#2403).
	if want := []FollowUpItem{{Text: "internal/x.go:12 is wrong", Path: "internal/x.go", Line: 12}}; !reflect.DeepEqual(pulls[0].FollowUps, want) || len(pulls[1].FollowUps) != 0 {
		t.Fatalf("follow-ups = %+v, %+v; want %+v, []", pulls[0].FollowUps, pulls[1].FollowUps, want)
	}
	// The list returns each pull request's labels (#1395).
	if !reflect.DeepEqual(pulls[0].Labels, []Label{{Name: "needs-answer"}, {Name: "bug"}}) || len(pulls[1].Labels) != 0 {
		t.Fatalf("labels = %v, %v; want [needs-answer bug], []", pulls[0].Labels, pulls[1].Labels)
	}
	if pulls[0].User.Login != "octo" || pulls[1].User.Login != "mallory" {
		t.Fatalf("authors = %q, %q; want octo, mallory", pulls[0].User.Login, pulls[1].User.Login)
	}
	if pulls[0].Head.Repo == nil || pulls[0].Head.Repo.FullName != "o/r" || pulls[0].FromFork() {
		t.Fatalf("head repo = %+v, want o/r (not a fork)", pulls[0].Head.Repo)
	}
	if pulls[1].Head.Repo == nil || pulls[1].Head.Repo.FullName != "mallory/r" || !pulls[1].FromFork() {
		t.Fatalf("head repo = %+v, want mallory/r (a fork)", pulls[1].Head.Repo)
	}
}

func TestClosedBy(t *testing.T) {
	for body, want := range map[string][]int{
		"Fixes #12":                     {12},
		"closes: #3, resolved #7":       {3, 7},
		"Fix #1\nfixes #1":              {1},
		"Fixes acme/app#4":              nil,
		"Refs #5":                       nil,
		"Fixes #0":                      nil,
		"":                              nil,
		"Resolves #2 and also fixed #8": {2, 8},
		// A closing word right after a negation doesn't count.
		"Doesn't fix #35":                     nil,
		"This won't close #35":                nil,
		"We don't resolve #35 here":           nil,
		"does NOT fix #35":                    nil,
		"not\n  fixes #35":                    nil,
		"Cannot fix #35 yet":                  nil,
		"Doesn\u2019t fix #35":                nil,
		"Doesn't fix #35, but fixes #36":      {36},
		"Fixes #36. Knot fixes #37":           {36, 37}, // "Knot" isn't "not"
		"Notes: fixes #38":                    {38},
		"Fixes #35 (the bug that can't wait)": {35},
	} {
		if got := ClosedBy(body); !reflect.DeepEqual(got, want) {
			t.Errorf("ClosedBy(%q) = %v, want %v", body, got, want)
		}
	}
}

func TestFollowUps(t *testing.T) {
	t.Parallel()
	item := func(text string) FollowUpItem { return FollowUpItem{Text: text} }
	long := strings.Repeat("é", FollowUpTextMax+20)
	var many strings.Builder
	many.WriteString("Follow-ups (not blocking):\n")
	for i := range MaxFollowUps + 5 {
		fmt.Fprintf(&many, "- item %d\n", i)
	}
	for _, c := range []struct {
		name, body string
		want       []FollowUpItem
	}{
		{"an HTML comment is no item", "## Follow-ups (not blocking)\n<!-- list them here -->\n<!--\n- hidden\n-->\n- real\n", []FollowUpItem{item("real")}},
		{"a code block is no item", "## Follow-ups (not blocking)\n```\n- in code\n```\n~~~\n- in code too\n~~~\n- real\n", []FollowUpItem{item("real")}},
		{"none at all", "Fixes #3\n\nAll good.", nil},
		{"heading and list", "Review on abc1234: Approve\n\n### Follow-ups (not blocking)\n- `internal/web/dispatch.go:42`: the cap is off by one; use <=\n* docs/guide/x.md:7 says the old name\n+ The Setup page doesn't say what to do next\n\nThanks!",
			[]FollowUpItem{
				{Text: "`internal/web/dispatch.go:42`: the cap is off by one; use <=", Path: "internal/web/dispatch.go", Line: 42},
				{Text: "docs/guide/x.md:7 says the old name", Path: "docs/guide/x.md", Line: 7},
				item("The Setup page doesn't say what to do next"),
			}},
		{"bold with colon, CRLF, numbered", "**Follow-ups (not blocking):**\r\n1. a.go:3 one\r\n2) two\r\n", []FollowUpItem{{Text: "a.go:3 one", Path: "a.go", Line: 3}, item("two")}},
		{"none inline", "Follow-ups (not blocking): None\n\nThanks for the work.", nil},
		{"none listed", "## Follow-ups (not blocking)\n- None.\n", nil},
		{"none plain", "## Follow-ups (not blocking)\n\n_None_\n\nMore text here.", nil},
		{"one inline item", "**Follow-ups (not blocking)**: cmd/x/main.go:9 leaks a file", []FollowUpItem{{Text: "cmd/x/main.go:9 leaks a file", Path: "cmd/x/main.go", Line: 9}}},
		{"nested and wrapped lines go with their item", "Follow-ups (not blocking)\n- first\n  - detail\n  more\n- second\nwrapped\n", []FollowUpItem{item("first detail more"), item("second wrapped")}},
		{"an indented list keeps its items apart", "Follow-ups (not blocking)\n  - one\n  - two\n", []FollowUpItem{item("one"), item("two")}},
		{"ends at a heading, a rule or a verdict", "Follow-ups (not blocking)\n- one\n## Next\n- not this\n\nFollow-ups (not blocking)\n- two\n---\n- not this\nFollow-ups (not blocking)\n- three\nReview on 0123456789abcdef: Approve\n- not this", []FollowUpItem{item("one"), item("two"), item("three")}},
		{"ends at text after the list", "Follow-ups (not blocking)\n- one\n\nThe rest of the review.\n- not this", []FollowUpItem{item("one")}},
		{"lines without a list", "Follow-ups (not blocking):\nfirst thing\nsecond thing\n\nAfter.", []FollowUpItem{item("first thing"), item("second thing")}},
		{"a sentence starting with the words isn't a heading", "Follow-ups (not blocking) are below the line.\n- not this", nil},
		{"a quote isn't a heading", "> Follow-ups (not blocking)\n> - not this", nil},
		{"path:line needs a dot or slash, no .., a line above 0", "Follow-ups (not blocking)\n- at 12:30 it fails\n- ../etc/passwd:1 x\n- Makefile.am:0 y\n- see (lib/a.go:5)", []FollowUpItem{item("at 12:30 it fails"), item("../etc/passwd:1 x"), item("Makefile.am:0 y"), {Text: "see (lib/a.go:5)", Path: "lib/a.go", Line: 5}}},
		{"text is cut", "Follow-ups (not blocking)\n- " + long, []FollowUpItem{item(strings.Repeat("é", FollowUpTextMax))}},
	} {
		if got := FollowUps(c.body); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: FollowUps = %+v, want %+v", c.name, got, c.want)
		}
	}
	if got := FollowUps(many.String()); len(got) != MaxFollowUps || got[0].Text != "item 0" {
		t.Errorf("many: %d items (first %+v), want %d", len(got), got[0], MaxFollowUps)
	}
}

func TestPartOf(t *testing.T) {
	for body, want := range map[string][]int{
		"Part of #1041 (its \"From #812\" section). Not \"Fixes\"": {1041},
		"part of: #3, part of #7":                                  {3, 7},
		"PART OF #2\npart  of #2":                                  {2},
		"Part of acme/app#4":                                       nil,
		"Fixes #5":                                                 nil,
		"Part of #0":                                               nil,
		"Apart of #6":                                              nil,
		"Partly of #6":                                             nil,
		"":                                                         nil,
		"Not part of #35":                                          nil,
		"This isn't part of #35":                                   nil,
		"Isn\u2019t part of #35, part of #36":                      {36},
	} {
		if got := PartOf(body); !reflect.DeepEqual(got, want) {
			t.Errorf("PartOf(%q) = %v, want %v", body, got, want)
		}
	}
}

func TestFixedTasks(t *testing.T) {
	for body, want := range map[string][]string{
		"Fixes mergepace:fix-main":                         {"mergepace:fix-main"},
		"FIXES MERGEPACE:FIX-MAIN.":                        {"mergepace:fix-main"},
		"closes: mergepace:fix-main (run 42)":              {"mergepace:fix-main"},
		"Fix mergepace:fix-main\nfixed mergepace:fix-main": {"mergepace:fix-main"},
		"Fixes #12":                nil,
		"About mergepace:fix-main": nil, // no closing word
		"Fixes mergepace:":         nil,
		"":                         nil,
		// The ref ends where the pattern ends.
		"Fixes mergepace:fix-main2":  {"mergepace:fix-main2"}, // another ref
		"Fixes mergepace:fix-main-x": {"mergepace:fix-main-x"},
		"Fixes mergepace:fix-main-":  nil,
		"Fixes mergepace:fix_main":   nil,
		// A closing word right after a negation doesn't count.
		"Doesn't fix mergepace:fix-main":      nil,
		"does NOT fix mergepace:fix-main":     nil,
		"Cannot fix mergepace:fix-main yet":   nil,
		"Doesn\u2019t fix mergepace:fix-main": nil,
		// Quoted or in backticks is read too.
		"Fixes `mergepace:fix-main`":                               {"mergepace:fix-main"},
		"Fixes \"mergepace:fix-main\".":                            {"mergepace:fix-main"},
		"Fixes 'mergepace:fix-main'":                               {"mergepace:fix-main"},
		"Fixes \u201cmergepace:fix-main\u201d":                     {"mergepace:fix-main"},
		"Doesn't fix `mergepace:fix-main`":                         nil,
		"Fixes `mergepace:fix-main2`":                              {"mergepace:fix-main2"},
		"Knot fixes mergepace:fix-main":                            {"mergepace:fix-main"},
		"Doesn't fix #35. Fixes mergepace:fix-main and closes #36": {"mergepace:fix-main"},
	} {
		if got := FixedTasks(body); !reflect.DeepEqual(got, want) {
			t.Errorf("FixedTasks(%q) = %v, want %v", body, got, want)
		}
	}
}

// A pull request whose head or base repository isn't known counts as a
// fork: the stricter answer, so it's never taken for an agent's (#448).
func TestFromForkUnknownIsAFork(t *testing.T) {
	repo := func(name string) *Repo { return &Repo{FullName: name} }
	for name, c := range map[string]struct {
		head, base *Repo
		want       bool
	}{
		"same repository":     {repo("o/r"), repo("o/r"), false},
		"other letter case":   {repo("O/R"), repo("o/r"), false},
		"a fork":              {repo("m/r"), repo("o/r"), true},
		"no head repository":  {nil, repo("o/r"), true},
		"head without a name": {repo(""), repo("o/r"), true},
		"no base repository":  {repo("o/r"), nil, true},
		"base without a name": {repo("o/r"), repo(""), true},
		"neither known":       {nil, nil, true},
	} {
		p := PullRequest{}
		p.Head.Repo, p.Base.Repo = c.head, c.base
		if got := p.FromFork(); got != c.want {
			t.Errorf("%s: FromFork = %v, want %v", name, got, c.want)
		}
	}
}

func TestPullChanges(t *testing.T) {
	t.Parallel()

	const sha = "0123456789abcdef0123456789abcdef01234567"
	files := `[{"filename":"lib/a","patch":"@@ -1 +1 @@\n-Subproject commit ` + sha + `\n+Subproject commit ` + sha + `"},` +
		`{"filename":"src/x.go","patch":"@@ -1 +1 @@\n-a\n+b"},` +
		`{"filename":"img/new.png","previous_filename":"img/old.png"},` +
		`{"filename":"deps/b","previous_filename":"vendor/b"},` +
		`{"filename":"gone.bin"}]`
	var trees int
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/r/pulls/5/files":
			fmt.Fprint(w, files)
		case "/repos/o/r/git/trees/head1":
			trees++
			fmt.Fprint(w, `{"tree":[{"path":"img/new.png","type":"blob"},{"path":"deps/b","type":"commit"}]}`)
		case "/repos/o/r/contents/.gitmodules": // it has submodules
			fmt.Fprint(w, `{"type":"file"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	ch, err := c.PullChangesAt(context.Background(), "o", "r", 5, "head1", "")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"lib/a", "src/x.go", "img/new.png", "img/old.png", "deps/b", "vendor/b", "gone.bin"}; !reflect.DeepEqual(ch.Files, want) || ch.Entries != 5 {
		t.Fatalf("files %v, %d entries", ch.Files, ch.Entries)
	}
	// gone.bin isn't at head: removed, maybe a submodule (fail closed).
	if want := []string{"lib/a", "deps/b", "vendor/b", "gone.bin"}; !reflect.DeepEqual(ch.Submodules, want) {
		t.Fatalf("submodules %v, want %v", ch.Submodules, want)
	}
	if trees != 1 {
		t.Fatalf("%d tree reads, want 1", trees)
	}
}

// PullEntryNames gives one name per entry: a rename is its new name only.
func TestPullEntryNames(t *testing.T) {
	t.Parallel()

	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"filename":"a.go"},{"filename":"img/new.png","previous_filename":"img/old.png"}]`)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	got, err := c.PullEntryNames(context.Background(), "o", "r", 5)
	if err != nil || !reflect.DeepEqual(got, []string{"a.go", "img/new.png"}) {
		t.Fatalf("got %v, %v", got, err)
	}
}

// With every patch there, the tree isn't read; an unreadable tree counts
// every file without a patch.
func TestPullChangesTree(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		files string
		want  []string
		trees int
	}{
		{`[{"filename":"a.go","patch":"@@ -1 +1 @@\n-a\n+b"}]`, nil, 0},
		{`[{"filename":"a.go","patch":"@@ -1 +1 @@\n-a\n+b"},{"filename":"a.png"}]`, []string{"a.png"}, 1},
	} {
		trees := 0
		srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/repos/o/r/pulls/5/files" {
				fmt.Fprint(w, c.files)
				return
			}
			trees++
			http.Error(w, "boom", http.StatusInternalServerError)
		}))
		cl := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
		ch, err := cl.PullChangesAt(context.Background(), "o", "r", 5, "head1", "")
		srv.Close()
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(ch.Submodules, c.want) || (trees > 0) != (c.trees > 0) {
			t.Fatalf("%s: submodules %v, %d tree reads", c.files, ch.Submodules, trees)
		}
	}
}

func TestGitlinkPatch(t *testing.T) {
	t.Parallel()

	sha := strings.Repeat("ab", 20)
	for patch, want := range map[string]bool{
		"@@ -1 +1 @@\n-Subproject commit " + sha + "\n+Subproject commit " + strings.Repeat("cd", 20): true,
		"@@ -0,0 +1 @@\n+Subproject commit " + sha:                                                    true,
		"@@ -1 +0,0 @@\n-Subproject commit " + sha:                                                    true,
		"@@ -0,0 +1 @@\n+Subproject commit " + strings.Repeat("ab", 32):                               true, // SHA-256
		"@@ -1 +1 @@\r\n+Subproject commit " + sha + "\r":                                             true,
		"@@ -1 +1 @@\n Subproject commit " + sha:                                                      false, // context, not a change
		"@@ -1 +1 @@\n+Subproject commit is a phrase":                                                 false,
		"@@ -1 +1 @@\n+Subproject commit " + strings.ToUpper(sha):                                     false,
		"": false,
	} {
		if got := gitlinkPatch(patch); got != want {
			t.Errorf("gitlinkPatch(%q) = %t, want %t", patch, got, want)
		}
	}
}

// PullBaseChanges reads the timeline page by page and keeps only the base
// branch changes; a timeline longer than it reads, or a change without a
// time, is an error, never a shorter answer (#1631).
func TestPullBaseChanges(t *testing.T) {
	t.Parallel()

	filler := func(n int) string {
		evs := make([]string, n)
		for i := range evs {
			evs[i] = `{"event":"commented","created_at":"2026-11-01T00:00:00Z"}`
		}
		return strings.Join(evs, ",")
	}
	var pages []string
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/issues/7/timeline" || r.URL.Query().Get("per_page") != "100" {
			t.Errorf("path = %s?%s", r.URL.Path, r.URL.RawQuery)
		}
		page := r.URL.Query().Get("page")
		pages = append(pages, page)
		if page == "1" {
			fmt.Fprint(w, `[{"event":"base_ref_changed","created_at":"2026-11-02T10:00:00Z"},{"event":"committed","sha":"abc"},`+filler(98)+`]`)
			return
		}
		fmt.Fprint(w, `[{"event":"base_ref_changed","created_at":"2026-11-01T09:00:00Z"}]`)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	got, err := c.PullBaseChanges(context.Background(), "o", "r", 7)
	if err != nil {
		t.Fatal(err)
	}
	want := []time.Time{time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC), time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)}
	if len(got) != 2 || !got[0].Equal(want[0]) || !got[1].Equal(want[1]) {
		t.Fatalf("changes = %v, want %v", got, want)
	}
	if !reflect.DeepEqual(pages, []string{"1", "2"}) {
		t.Errorf("pages read = %v", pages)
	}
}

func TestPullBaseChangesFailsClosed(t *testing.T) {
	t.Parallel()

	full := `[` + strings.TrimSuffix(strings.Repeat(`{"event":"commented","created_at":"2026-11-01T00:00:00Z"},`, 100), ",") + `]`
	var reads atomic.Int64
	long := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		fmt.Fprint(w, full)
	}))
	defer long.Close()
	c := &Client{BaseURL: long.URL, HTTP: githubtest.HTTP(long)}
	if got, err := c.PullBaseChanges(context.Background(), "o", "r", 7); !errors.Is(err, ErrTimelineTooLong) || got != nil {
		t.Fatalf("long timeline: %v %v", got, err)
	}
	if n := reads.Load(); n != timelinePages {
		t.Errorf("pages read = %d, want %d", n, timelinePages)
	}

	untimed := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"event":"base_ref_changed"}]`)
	}))
	defer untimed.Close()
	c = &Client{BaseURL: untimed.URL, HTTP: githubtest.HTTP(untimed)}
	if got, err := c.PullBaseChanges(context.Background(), "o", "r", 7); err == nil || got != nil {
		t.Fatalf("a change without a time: %v %v", got, err)
	}

	broken := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer broken.Close()
	c = &Client{BaseURL: broken.URL, HTTP: githubtest.HTTP(broken)}
	if _, err := c.PullBaseChanges(context.Background(), "o", "r", 7); err == nil {
		t.Fatal("a failed read answered")
	}
}

// A removed file without a patch isn't a submodule when the base tree says
// it was a blob; an unreadable or cut-short tree counts it (fail closed).
func TestPullChangesAtBase(t *testing.T) {
	t.Parallel()

	const files = `[{"filename":"img/gone.png"},{"filename":"lib/sub"}]`
	for name, c := range map[string]struct {
		base string
		want []string
	}{
		"blob":       {`{"tree":[{"path":"img/gone.png","type":"blob"},{"path":"lib/sub","type":"commit"}]}`, []string{"lib/sub"}},
		"truncated":  {`{"truncated":true,"tree":[{"path":"img/gone.png","type":"blob"}]}`, []string{"img/gone.png", "lib/sub"}},
		"unreadable": {``, []string{"img/gone.png", "lib/sub"}},
	} {
		srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/repos/o/r/pulls/5/files":
				fmt.Fprint(w, files)
			case "/repos/o/r/git/trees/head1":
				fmt.Fprint(w, `{"tree":[{"path":"README.md","type":"blob"}]}`)
			case "/repos/o/r/contents/.gitmodules":
				if r.URL.Query().Get("ref") == "head1" {
					http.NotFound(w, r) // removed with the submodule
					return
				}
				fmt.Fprint(w, `{"type":"file"}`)
			case "/repos/o/r/git/trees/base1":
				if c.base == "" {
					http.Error(w, "boom", http.StatusInternalServerError)
					return
				}
				fmt.Fprint(w, c.base)
			default:
				http.NotFound(w, r)
			}
		}))
		cl := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
		ch, err := cl.PullChangesAt(context.Background(), "o", "r", 5, "head1", "base1")
		srv.Close()
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(ch.Submodules, c.want) {
			t.Errorf("%s: submodules %v, want %v", name, ch.Submodules, c.want)
		}
	}
}

func TestPullsActiveSinceFillsCloses(t *testing.T) {
	t.Parallel()
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"number":9,"state":"closed","updated_at":"2026-11-22T06:00:00Z","merged_at":"2026-11-22T05:00:00Z","head":{"ref":"a"},"base":{"ref":"main","repo":{"full_name":"o/r"}},"body":"Fixes #155. Part of #3."},`+
			`{"number":8,"updated_at":"2026-11-22T05:00:00Z","head":{"ref":"b"},"base":{"ref":"dev"},"body":null}]`)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	pulls, err := c.PullsActiveSince(context.Background(), "o", "r", time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(pulls) != 2 || pulls[0].Number != 9 || pulls[0].MergedAt == nil || pulls[0].Head.Ref != "a" || pulls[1].Number != 8 {
		t.Fatalf("pulls = %+v", pulls)
	}
	if !reflect.DeepEqual(pulls[0].Closes, []int{155}) || len(pulls[1].Closes) != 0 {
		t.Fatalf("closes = %v, %v; want [155], []", pulls[0].Closes, pulls[1].Closes)
	}
	if pulls[0].Base.Repo == nil || pulls[0].Base.Repo.FullName != "o/r" {
		t.Fatalf("base repo = %+v, want o/r", pulls[0].Base.Repo)
	}
	if pulls[0].BaseRef != "main" || pulls[1].BaseRef != "dev" {
		t.Fatalf("base refs = %q, %q; want main, dev", pulls[0].BaseRef, pulls[1].BaseRef)
	}
}

func TestPullRequestKeepsMergeCommitSHA(t *testing.T) {
	t.Parallel()
	var p PullRequest
	if err := json.Unmarshal([]byte(`{"number":7,"merge_commit_sha":"abc123"}`), &p); err != nil {
		t.Fatal(err)
	}
	if p.MergeCommitSHA != "abc123" {
		t.Errorf("MergeCommitSHA = %q, want abc123", p.MergeCommitSHA)
	}
}
