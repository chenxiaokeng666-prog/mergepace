package gitlab

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost"
)

func sha(c string) string { return strings.Repeat(c, 40) }

// moveFake answers project 101's commits, merge bases and compares. commits
// maps a SHA to its parents; onBase lists the commits the branch contains;
// diffs is what a compare to a SHA answers. calls records each read.
type moveFake struct {
	commits map[string][]string
	onBase  map[string]bool
	diffs   map[string][]map[string]any
	timeout bool
	mu      sync.Mutex
	calls   []string
}

func (f *moveFake) serve(t *testing.T) *httptest.Server {
	srv, _ := fakeGitLabWith(t, func(w http.ResponseWriter, r *http.Request, p string) bool {
		if !strings.HasPrefix(p, "/projects/101/repository/") {
			return false
		}
		f.mu.Lock()
		f.calls = append(f.calls, p)
		f.mu.Unlock()
		write := func(v any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(v)
		}
		switch {
		case strings.HasPrefix(p, "/projects/101/repository/commits/"):
			id := strings.TrimPrefix(p, "/projects/101/repository/commits/")
			parents, ok := f.commits[id]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return true
			}
			write(map[string]any{"id": id, "parent_ids": parents})
		case p == "/projects/101/repository/merge_base":
			refs := r.URL.Query()["refs[]"]
			if len(refs) != 2 || refs[1] != "main" {
				t.Errorf("merge_base refs = %v; want a commit and main", refs)
			}
			if f.onBase[refs[0]] {
				write(map[string]any{"id": refs[0]})
			} else {
				write(map[string]any{"id": sha("9")}) // an older commit
			}
		case p == "/projects/101/repository/compare":
			q := r.URL.Query()
			if q.Get("from") != sha("9") && !f.onBase[q.Get("from")] {
				t.Errorf("compare from %q; want a merge base", q.Get("from"))
			}
			write(map[string]any{"compare_timeout": f.timeout, "diffs": f.diffs[q.Get("to")]})
		default:
			return false
		}
		return true
	})
	return srv
}

func fileDiff(path, diff string) map[string]any {
	return map[string]any{"old_path": path, "new_path": path, "diff": diff}
}

// cleanMove is a merge of main (parent c, on the branch) on top of the
// approved commit a, with the same own change on both.
func cleanMove() *moveFake {
	own := []map[string]any{fileDiff("x.go", "@@ -1 +1 @@\n-a\n+b\n")}
	moved := []map[string]any{fileDiff("x.go", "@@ -9 +9 @@\n-a\n+b\n")}
	return &moveFake{
		commits: map[string][]string{sha("b"): {sha("a"), sha("c")}, sha("a"): {sha("8")}},
		onBase:  map[string]bool{sha("c"): true},
		diffs:   map[string][]map[string]any{sha("a"): own, sha("b"): moved},
	}
}

func read(t *testing.T, f *moveFake, approved, head string) (codehost.HeadMove, error) {
	t.Helper()
	return newAdapter(t, f.serve(t)).ReadHeadMove(t.Context(), "101", approved, head, "main")
}

func TestReadHeadMoveCleanMerge(t *testing.T) {
	t.Parallel()
	m, err := read(t, cleanMove(), sha("a"), sha("b"))
	if err != nil {
		t.Fatal(err)
	}
	if !m.LinksComplete || len(m.Links) != 1 || m.Links[0].SHA != sha("b") || len(m.Links[0].Parents) != 2 {
		t.Errorf("links = %+v complete=%v; want one merge link, complete", m.Links, m.LinksComplete)
	}
	if !m.OnBase[sha("c")] || len(m.OnBase) != 1 {
		t.Errorf("OnBase = %v; want the merged-in parent on the branch", m.OnBase)
	}
	if !m.ApprovedDiff.Complete || !m.HeadDiff.Complete || m.ApprovedDiff.MergeBase != sha("9") {
		t.Errorf("diffs = %+v %+v; want both complete from the merge base", m.ApprovedDiff, m.HeadDiff)
	}
	if id := m.ApprovedDiff.Files["x.go"]; id == "" || id != m.HeadDiff.Files["x.go"] {
		t.Errorf("patch ids %q vs %q; want equal and read", id, m.HeadDiff.Files["x.go"])
	}
	if m.Approved != sha("a") || m.Head != sha("b") || m.Base != "main" {
		t.Errorf("asked = %+v", m)
	}
}

func TestReadHeadMoveStopsEarly(t *testing.T) {
	t.Parallel()
	t.Run("rebase", func(t *testing.T) {
		t.Parallel()
		f := cleanMove()
		f.commits[sha("b")] = []string{sha("d")} // not a merge
		m, err := read(t, f, sha("a"), sha("b"))
		if err != nil || m.LinksComplete || m.OnBase != nil || len(m.Links) != 1 {
			t.Errorf("= %+v, %v; want one link, incomplete, nothing more read", m, err)
		}
		if len(f.calls) != 1 {
			t.Errorf("calls = %v; want only the commit", f.calls)
		}
	})
	t.Run("merge of another commit", func(t *testing.T) {
		t.Parallel()
		f := cleanMove()
		f.commits[sha("b")] = []string{sha("d"), sha("c")}
		f.commits[sha("d")] = []string{sha("7")} // not a merge: the walk ends
		m, err := read(t, f, sha("a"), sha("b"))
		if err != nil || m.LinksComplete || m.OnBase != nil {
			t.Errorf("= %+v, %v; want a walk that doesn't reach the approved commit", m, err)
		}
	})
	t.Run("merged-in commit not on the branch", func(t *testing.T) {
		t.Parallel()
		f := cleanMove()
		f.onBase = nil
		m, err := read(t, f, sha("a"), sha("b"))
		if err != nil || !m.LinksComplete || m.OnBase[sha("c")] || len(m.OnBase) != 1 {
			t.Errorf("= %+v, %v; want the parent marked off the branch", m, err)
		}
		if m.ApprovedDiff.Files != nil || m.HeadDiff.Files != nil {
			t.Errorf("diffs were read after a parent off the branch: %+v", m)
		}
	})
	t.Run("chain over the limit", func(t *testing.T) {
		t.Parallel()
		f := cleanMove()
		f.commits = map[string][]string{}
		for i := range codehost.MaxMoveLinks + 5 {
			f.commits[chainID(i)] = []string{chainID(i + 1), sha("c")}
		}
		head := chainID(0)
		m, err := read(t, f, sha("a"), head)
		if err != nil || m.LinksComplete || len(m.Links) != codehost.MaxMoveLinks || m.OnBase != nil {
			t.Errorf("links = %d complete=%v err=%v; want %d, incomplete", len(m.Links), m.LinksComplete, err, codehost.MaxMoveLinks)
		}
	})
}

func chainID(i int) string {
	return strings.Repeat("e", 36) + string(rune('0'+i/100%10)) + string(rune('0'+i/10%10)) + string(rune('0'+i%10)) + "f"
}

func TestReadHeadMoveCutShort(t *testing.T) {
	t.Parallel()
	cases := map[string]func(*moveFake){
		"compare timeout": func(f *moveFake) { f.timeout = true },
		"collapsed": func(f *moveFake) {
			f.diffs[sha("b")] = []map[string]any{{"old_path": "x.go", "new_path": "x.go", "diff": "", "collapsed": true}}
		},
		"too large": func(f *moveFake) {
			f.diffs[sha("b")] = []map[string]any{{"old_path": "x.go", "new_path": "x.go", "diff": "@@\n+x\n", "too_large": true}}
		},
		"empty diff": func(f *moveFake) { f.diffs[sha("b")] = []map[string]any{fileDiff("x.go", "")} },
		"at the limit": func(f *moveFake) {
			var d []map[string]any
			for range compareFilesMax {
				d = append(d, fileDiff("x.go", "@@\n+x\n"))
			}
			f.diffs[sha("b")] = d
		},
	}
	for name, cut := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := cleanMove()
			cut(f)
			m, err := read(t, f, sha("a"), sha("b"))
			if err != nil {
				t.Fatal(err)
			}
			if m.HeadDiff.Complete && m.HeadDiff.Files["x.go"] != "" {
				t.Errorf("head diff = %+v; want incomplete or unread", m.HeadDiff)
			}
		})
	}
}

func TestReadHeadMoveRename(t *testing.T) {
	t.Parallel()
	f := cleanMove()
	rename := map[string]any{"old_path": "old.go", "new_path": "new.go", "renamed_file": true, "diff": ""}
	f.diffs[sha("a")], f.diffs[sha("b")] = []map[string]any{rename}, []map[string]any{rename}
	m, err := read(t, f, sha("a"), sha("b"))
	if err != nil {
		t.Fatal(err)
	}
	h := m.HeadDiff.Files
	if h["old.go"] == "" || h["old.go"] != h["new.go"] || h["new.go"] != m.ApprovedDiff.Files["new.go"] {
		t.Errorf("files = %v; want both names with one patch id", h)
	}
}

func TestReadHeadMoveFailsClosed(t *testing.T) {
	t.Parallel()
	t.Run("not full SHAs send nothing", func(t *testing.T) {
		t.Parallel()
		f := cleanMove()
		a := newAdapter(t, f.serve(t))
		for _, c := range [][2]string{{"main", sha("b")}, {sha("a"), "abc123"}} {
			m, err := a.ReadHeadMove(t.Context(), "101", c[0], c[1], "main")
			if err != nil || len(m.Links) != 0 || m.LinksComplete {
				t.Errorf("%v = %+v, %v; want nothing", c, m, err)
			}
		}
		if len(f.calls) != 0 {
			t.Errorf("calls = %v; want none", f.calls)
		}
	})
	t.Run("unknown repository", func(t *testing.T) {
		t.Parallel()
		a := newAdapter(t, httptest.NewTLSServer(http.NotFoundHandler()))
		if _, err := a.ReadHeadMove(t.Context(), "x/y", sha("a"), sha("b"), "main"); err == nil {
			t.Error("want an error for a repository that isn't an ID")
		}
	})
	t.Run("a commit that can't be read", func(t *testing.T) {
		t.Parallel()
		f := cleanMove()
		delete(f.commits, sha("b"))
		if _, err := read(t, f, sha("a"), sha("b")); err == nil {
			t.Error("want an error")
		}
	})
	t.Run("a commit answered under another SHA", func(t *testing.T) {
		t.Parallel()
		srv, _ := fakeGitLabWith(t, func(w http.ResponseWriter, r *http.Request, p string) bool {
			if !strings.HasPrefix(p, "/projects/101/repository/commits/") {
				return false
			}
			_, _ = w.Write([]byte(`{"id":"` + sha("7") + `","parent_ids":[]}`))
			return true
		})
		if _, err := newAdapter(t, srv).ReadHeadMove(t.Context(), "101", sha("a"), sha("b"), "main"); err == nil {
			t.Error("want an error")
		}
	})
}
