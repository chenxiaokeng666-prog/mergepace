package route

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/github"
)

func TestFolderOf(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		path string
		dir  string
		deep bool
	}{
		{"internal/web/server.go", "internal/web", false},
		{"internal/web/server_test.go", "internal/web", false},
		{"internal/web/testdata/a/b.golden", "internal/web", false},
		{"internal/web/templates/rules.html", "internal/web/templates", false},
		{"internal/route/**", "internal/route", true},
		{"internal/**/x.go", "internal", true},
		{"internal/web/*.go", "internal/web", false},
		{"docs/", "docs", true},
		{"docs/guide/whats-new/2026-12-12-6451-x.md", "docs/guide/whats-new", false},
		{"./go.mod", ".", false},
		{"docs/guide/**/*.md", "docs/guide", true},
		{".github/workflows/ci.yml", ".github/workflows", false},
		{"**", ".", true},
	} {
		if f := folderOfPath(tc.path); f.dir != tc.dir || f.deep != tc.deep {
			t.Errorf("%q: got %q deep %v, want %q deep %v", tc.path, f.dir, f.deep, tc.dir, tc.deep)
		}
	}
}

// folderFake has five file-disjoint tasks in internal/web, a task in
// internal/route, and n open agent pull requests in internal/web.
func folderFake(open int) *fake {
	f := baseFake()
	f.issues = nil
	for i := 1; i <= 5; i++ {
		f.issues = append(f.issues, github.Issue{Number: 20 + i, Title: "Web", Body: fmt.Sprintf("Paths: internal/web/page%d.go", i)})
	}
	f.issues = append(f.issues, github.Issue{Number: 30, Title: "Route", Body: "Paths: internal/route/a.go"})
	f.open, f.files = nil, map[int][]string{}
	for i := 0; i < open; i++ {
		n := 100 + i
		f.open = append(f.open, samePull(n, fmt.Sprintf("claude/%d-x", n), "claude[bot]"))
		f.files[n] = []string{fmt.Sprintf("internal/web/other%d.go", i)}
	}
	return f
}

// Five free, file-disjoint tasks in one folder: only as many as the limit
// are handed out while the pull requests there are open, and a task in
// another folder goes out first.
func TestFolderCapHandsOutOnlyTheLimit(t *testing.T) {
	t.Parallel()
	r := newRouter(t, folderFake(1))
	r.Config.Pace.MaxOpenPerFolder = 2
	// One open in internal/web: the task in the idle folder goes first.
	res, err := r.Next(context.Background(), "acme/app", "builder-1")
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Assigned || res.Task.Ref != "#30" {
		t.Fatalf("got %+v, want #30 (another folder) first", res)
	}
	// Then one more in internal/web fits under the limit (1 open + 0 claims).
	res = next(t, r, "builder-2")
	if res.Status != Assigned || !strings.HasPrefix(res.Task.Paths[0], "internal/web/") {
		t.Fatalf("got %+v, want a task in internal/web", res)
	}
	// 1 pull request + 1 claim: the folder is at its limit.
	res = next(t, r, "builder-3")
	if res.Status != Wait || res.Why != FilesInUse {
		t.Fatalf("got %+v, want a wait while internal/web is full", res)
	}
	if !strings.HasPrefix(res.Reason, "folder_busy: internal/web (2 open)") {
		t.Errorf("reason %q doesn't name the folder", res.Reason)
	}
	if len(res.Skipped) != 4 || res.Skipped[0].Kind != SkipFolderBusy {
		t.Errorf("skipped %+v, want the four other tasks held for the folder", res.Skipped)
	}
}

// With two pull requests already open, none of the folder's tasks goes out.
func TestFolderCapRefusesAtTheLimit(t *testing.T) {
	t.Parallel()
	f := folderFake(2)
	f.issues = f.issues[:5] // only the folder's own tasks
	r := newRouter(t, f)
	r.Config.Pace.MaxOpenPerFolder = 2
	res := next(t, r, "builder-1")
	if res.Status != Wait || !strings.HasPrefix(res.Reason, "folder_busy: internal/web (2 open)") {
		t.Fatalf("got %+v, want folder_busy", res)
	}
	// A higher limit hands one out; a limit Mergepace can't read is the
	// strictest, never looser.
	r = newRouter(t, f)
	r.Config.Pace.MaxOpenPerFolder = 3
	if res := next(t, r, "builder-1"); res.Status != Assigned {
		t.Fatalf("limit 3: got %+v, want a task", res)
	}
	r = newRouter(t, f)
	r.Config.Pace.MaxOpenPerFolder = -4
	if res := next(t, r, "builder-1"); res.Status != Wait || res.Why != FilesInUse {
		t.Fatalf("unreadable limit counts as 1, with 2 open it is full: got %+v", res)
	}
}

// The queue shows the busy folder and how many tasks wait for it, and a
// person's pull request or a task without Paths isn't held by it.
func TestFolderQueueNamesBusyFolders(t *testing.T) {
	t.Parallel()
	f := folderFake(2)
	r := newRouter(t, f)
	q, err := r.Queue(context.Background(), "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if len(q.Folders) != 1 || q.Folders[0].Folder != "internal/web" || q.Folders[0].Open != 2 || q.Folders[0].Waiting != 5 {
		t.Fatalf("folders %+v", q.Folders)
	}
	if got := q.Folders[0].Words(); got != "internal/web: 2 open, 5 tasks wait" {
		t.Errorf("words %q", got)
	}
	if q.Ready != 1 {
		t.Errorf("ready %d, want only the task in the other folder", q.Ready)
	}
	f = folderFake(2)
	f.open[0] = samePull(100, "feature/x", "octo")
	f.open[1] = samePull(101, "feature/y", "octo")
	q, err = newRouter(t, f).Queue(context.Background(), "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if len(q.Folders) != 0 || q.Ready < 5 {
		t.Errorf("people's pull requests held tasks: %+v ready %d", q.Folders, q.Ready)
	}
}

// Markdown files and images change no folder: a docs-only task is never
// held by a full folder, and docs-only pull requests don't fill one.
func TestFolderIgnoresDocsOnlyFiles(t *testing.T) {
	t.Parallel()
	if got := foldersOf([]string{"docs/a.md", "docs/img/x.png"}); len(got) != 0 {
		t.Errorf("folders %+v, want none", got)
	}
	f := folderFake(2)
	f.issues = []github.Issue{{Number: 40, Title: "Docs", Body: "Paths: internal/web/README.md"}}
	res := next(t, newRouter(t, f), "builder-1")
	if res.Status != Assigned || res.Task.Ref != "#40" {
		t.Errorf("got %+v, want the docs task", res)
	}
}

func TestFileFolder(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		file string
		dir  string
		all  bool
	}{
		{"internal/web/a.go", "internal/web", false},
		{"/internal/web/testdata/x/y.golden", "internal/web", false},
		{"go.mod", ".", true},
		{"testdata/x.txt", ".", true},
	} {
		if dir, all := FileFolder(tc.file); dir != tc.dir || all != tc.all {
			t.Errorf("%q: got %q %v, want %q %v", tc.file, dir, all, tc.dir, tc.all)
		}
	}
}

// routing.folders_first: on (the default) hands out the task in the folder
// with nothing open first; off keeps the plain order (#6680).
func TestFoldersFirstSwitch(t *testing.T) {
	t.Parallel()
	off := false
	for _, tc := range []struct {
		name  string
		first *bool
		want  string
	}{
		{"not set is on", nil, "#30"},
		{"on", new(true), "#30"},
		{"off", &off, "#21"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRouter(t, folderFake(1))
			r.Config.Routing.FoldersFirst = tc.first
			res, err := r.Next(context.Background(), "acme/app", "builder-1")
			if err != nil {
				t.Fatal(err)
			}
			if res.Status != Assigned || res.Task.Ref != tc.want {
				t.Fatalf("got %+v, want %s", res, tc.want)
			}
		})
	}
}
