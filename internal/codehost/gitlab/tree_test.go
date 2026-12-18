package gitlab

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost"
)

// treeFake serves project top/sub/app's branches, tree and files; the
// tree has n entries, two pages' worth at 100 each when n > 100.
func treeFake(t *testing.T, n int) func(http.ResponseWriter, *http.Request, string) bool {
	return func(w http.ResponseWriter, r *http.Request, p string) bool {
		const base = "/projects/top%2Fsub%2Fapp"
		switch {
		case p == base+"/repository/branches/main":
			_, _ = w.Write([]byte(`{"name":"main","commit":{"id":"` + headSHA + `"}}`))
		case p == base+"/repository/branches/odd":
			_, _ = w.Write([]byte(`{"commit":{"id":"not-a-sha"}}`))
		case p == base+"/repository/tree":
			q := r.URL.Query()
			if q.Get("recursive") != "true" || q.Get("ref") != headSHA || q.Get("per_page") != "100" {
				t.Errorf("tree read with %s", r.URL.RawQuery)
			}
			pg, _ := strconv.Atoi(q.Get("page"))
			pg = max(pg, 1)
			var items []string
			for i := (pg - 1) * 100; i < min(pg*100, n); i++ {
				typ := "blob"
				if i%10 == 0 {
					typ = "tree"
				}
				items = append(items, fmt.Sprintf(`{"path":"d/f%d","type":%q}`, i, typ))
			}
			if pg*100 < n {
				w.Header().Set("X-Next-Page", strconv.Itoa(pg+1))
			}
			_, _ = w.Write([]byte("[" + strings.Join(items, ",") + "]"))
		case p == base+"/repository/files/CODEOWNERS/raw":
			_, _ = w.Write([]byte("* @top\n"))
		case p == base+"/repository/files/big/raw":
			_, _ = w.Write([]byte(strings.Repeat("x", maxFileBytes+10)))
		case p == base+"/repository/files/boom/raw":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			return false
		}
		return true
	}
}

func TestTreeReads(t *testing.T) {
	t.Parallel()
	srv, _ := fakeGitLabWith(t, treeFake(t, 250))
	a := newAdapter(t, srv)
	ctx := context.Background()

	if b, err := a.DefaultBranch(ctx, "top/sub", "app"); err != nil || b != "main" {
		t.Fatalf("DefaultBranch = %q, %v", b, err)
	}
	if h, err := a.BranchHead(ctx, "top/sub", "app", "main"); err != nil || h != headSHA {
		t.Fatalf("BranchHead = %q, %v", h, err)
	}
	if _, err := a.BranchHead(ctx, "top/sub", "app", "odd"); err == nil {
		t.Fatal("a head that isn't a commit ID was accepted")
	}
	paths, complete, err := a.TreePaths(ctx, "top/sub", "app", headSHA)
	if err != nil || !complete || len(paths) != 250 || paths[0] != "d/f0" {
		t.Fatalf("TreePaths = %d paths, complete %v, %v", len(paths), complete, err)
	}
	body, found, err := a.ReadFile(ctx, "top/sub", "app", headSHA, "CODEOWNERS")
	if err != nil || !found || string(body) != "* @top\n" {
		t.Fatalf("ReadFile = %q, %v, %v", body, found, err)
	}
	if _, found, err := a.ReadFile(ctx, "top/sub", "app", headSHA, "missing.txt"); err != nil || found {
		t.Fatalf("missing file: found %v, err %v", found, err)
	}
}

func TestTreeCutAtMaxEntries(t *testing.T) {
	t.Parallel()
	srv, _ := fakeGitLabWith(t, treeFake(t, codehost.MaxTreeEntries+300))
	a := newAdapter(t, srv)
	paths, complete, err := a.TreePaths(context.Background(), "top/sub", "app", headSHA)
	if err != nil || complete || len(paths) != codehost.MaxTreeEntries {
		t.Fatalf("got %d paths, complete %v, %v", len(paths), complete, err)
	}
}

func TestTreeFailuresAreErrors(t *testing.T) {
	t.Parallel()
	srv, _ := fakeGitLabWith(t, treeFake(t, 3))
	a := newAdapter(t, srv)
	ctx := context.Background()
	if _, _, err := a.ReadFile(ctx, "top/sub", "app", headSHA, "boom"); err == nil {
		t.Error("a 500 on a file read was not an error")
	}
	if _, _, err := a.ReadFile(ctx, "top/sub", "app", headSHA, "big"); err == nil {
		t.Error("a file over the cap was returned")
	}
	if _, err := a.DefaultBranch(ctx, "broken", "app"); err == nil || errors.Is(err, codehost.ErrNotFound) {
		t.Errorf("a 500 on the project = %v, want a plain error", err)
	}
	if _, _, err := a.TreePaths(ctx, "broken", "app", headSHA); err == nil {
		t.Error("a failing tree read was not an error")
	}
}

func TestTreeRefusesBadNames(t *testing.T) {
	t.Parallel()
	srv, hits := fakeGitLabWith(t, treeFake(t, 3))
	a := newAdapter(t, srv)
	ctx := context.Background()
	for _, c := range [][2]string{{"../x", "app"}, {"top", ".."}, {"", "app"}, {"top", ""}, {"top//sub", "app"}, {"top", "a/b"}} {
		if _, err := a.DefaultBranch(ctx, c[0], c[1]); !errors.Is(err, codehost.ErrNotFound) {
			t.Errorf("DefaultBranch(%q, %q) = %v", c[0], c[1], err)
		}
		if _, _, err := a.TreePaths(ctx, c[0], c[1], headSHA); err == nil {
			t.Errorf("TreePaths(%q, %q) was allowed", c[0], c[1])
		}
	}
	if _, _, err := a.ReadFile(ctx, "top/sub", "app", headSHA, "../secret"); err == nil {
		t.Error("a path with .. was read")
	}
	if hits.Load() != 0 {
		t.Errorf("%d calls reached the server for refused names", hits.Load())
	}
}
