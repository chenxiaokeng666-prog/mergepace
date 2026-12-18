package web

import (
	"context"
	"slices"
	"testing"
)

// prDirs counts a doc next to code as changing its folder, as
// changedDirsWith does for the base branch's changes (#4062).
func TestPRDirsDocsNextToCode(t *testing.T) {
	t.Parallel()

	docs := docsFactsOf([]string{"web/app.ts", "web/README.md", "docs/guide/guide.go", "docs/plain/a.md"}, true)
	for name, c := range map[string]struct {
		files []string
		docs  *docsFacts
		want  []string
	}{
		"doc beside code":      {[]string{"web/README.md"}, docs, []string{"web"}},
		"doc below code":       {[]string{"docs/guide/deep/y.md"}, docs, []string{"docs/guide/deep"}},
		"docs-only folder":     {[]string{"docs/plain/a.md", "docs/plain/shot.png"}, docs, nil},
		"list unreadable":      {[]string{"docs/plain/a.md"}, &docsFacts{unknown: true}, []string{"docs/plain"}},
		"no facts: docs count": {[]string{"web/README.md"}, nil, nil},
	} {
		if dirs, all := prDirs(c.files, false, nil, c.docs); !slices.Equal(dirs, c.want) || all {
			t.Errorf("%s: got %v %v, want %v", name, dirs, all, c.want)
		}
	}
}

// Two pull requests in one folder, one changing only a doc next to code
// there: they hold each other for a fresh base; a pull request changing
// only a doc in a docs-only folder still counts for no folder (#4062).
func TestFreshTakeDocsNextToCode(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		file, other string
		dirs        []string
	}{
		"doc next to code": {"web/README.md", "web", []string{"web"}},
		"docs-only folder": {"docs/plain/a.md", "docs/plain", nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			app, h := approvedSite(t, true)
			app.pickerHost = &pickerFake{head: "m1", paths: []string{
				"go.mod", "web/app.ts", "web/README.md", "docs/plain/a.md", "docs/plain/shot.png",
			}}
			h.mu.Lock()
			h.files = `[{"filename":"` + c.file + `"}]`
			h.mu.Unlock()

			app.forgetMerge("acme/app")
			ans, err := app.decideMerge(context.Background(), "acme/app", 42)
			if err != nil {
				t.Fatal(err)
			}
			if !ans.Allowed || !slices.Equal(ans.dirs, c.dirs) || ans.dirsAll {
				t.Fatalf("#42 changing %s: allowed %v, folders %v %v, want %v", c.file, ans.Allowed, ans.dirs, ans.dirsAll, c.dirs)
			}
			if app.freshHold(&ans, false) {
				t.Fatalf("#42 first: held %+v", ans)
			}
			other := &mergeAnswer{Repo: "acme/app", PR: 43, Head: "def456", base: "main", baseSHA: "base123", dirs: []string{c.other}}
			other.Allowed = true
			held := app.freshHold(other, false)
			if want := c.dirs != nil; held != want {
				t.Fatalf("#43 in %s held %v, want %v: %+v", c.other, held, want, other)
			}
			if held && other.brake != "Waiting: #42 merges first" {
				t.Fatalf("#43: %q", other.brake)
			}
		})
	}
}
