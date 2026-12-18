package gitlab

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost"
)

var (
	winFrom = time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	winTo   = time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
)

func winMR(iid int, state, created string, extra map[string]any) map[string]any {
	m := mr(iid, state, headSHA, map[string]any{"created_at": created})
	for k, v := range extra {
		m[k] = v
	}
	return m
}

func winPipe(id int, ref, created string) map[string]any {
	return map[string]any{"id": id, "sha": headSHA, "ref": ref, "status": "success", "source": "push",
		"created_at": created, "updated_at": created}
}

// windowed answers project 101's history; project 102 answers badly.
func windowed(w http.ResponseWriter, r *http.Request, p string) bool {
	q := r.URL.Query()
	switch p {
	case "/projects/101/merge_requests":
		if q.Get("state") != "all" || q.Get("created_before") != "2026-11-20T00:00:00Z" || q.Get("updated_after") != "2026-11-10T00:00:00Z" {
			w.WriteHeader(http.StatusBadRequest)
			return true
		}
		pageOf(w, r, []any{
			winMR(1, "opened", "2026-11-05T00:00:00Z", nil),
			winMR(2, "merged", "2026-11-05T00:00:00Z", map[string]any{"merged_at": "2026-11-12T00:00:00Z", "closed_at": nil}),
			winMR(3, "closed", "2026-11-01T00:00:00Z", map[string]any{"closed_at": "2026-11-02T00:00:00Z"}),
			winMR(4, "opened", "2026-11-25T00:00:00Z", nil),
			winMR(5, "closed", "2026-11-11T00:00:00Z", map[string]any{"closed_at": "2026-11-15T00:00:00Z"}),
			winMR(6, "merged", "2026-11-01T00:00:00Z", map[string]any{"merged_at": "2026-11-03T00:00:00Z", "closed_at": "2026-11-12T00:00:00Z"}),
		})
	case "/projects/101/pipelines":
		if q.Get("updated_after") != "2026-11-10T00:00:00Z" || q.Get("created_before") != "2026-11-20T00:00:00Z" {
			w.WriteHeader(http.StatusBadRequest)
			return true
		}
		all := []any{
			winPipe(10, "main", "2026-11-09T23:59:59Z"), // before the window
			winPipe(11, "main", "2026-11-10T00:00:00Z"), // the window's start counts
			winPipe(12, "feat-1", "2026-11-15T00:00:00Z"),
			winPipe(13, "main", "2026-11-20T00:00:00Z"), // the window's end doesn't
		}
		var out []any
		for _, v := range all {
			if ref := q.Get("ref"); ref == "" || v.(map[string]any)["ref"] == ref {
				out = append(out, v)
			}
		}
		pageOf(w, r, out)
	case "/projects/102/merge_requests":
		pageOf(w, r, []any{winMR(1, "merged", "2026-11-05T00:00:00Z", map[string]any{"merged_at": nil, "closed_at": nil})})
	case "/projects/102/pipelines", "/projects/500/pipelines", "/projects/500/merge_requests":
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"message":"boom ` + token + `"}`))
	case "/projects/103/pipelines":
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode("not a list")
	default:
		return false
	}
	return true
}

func TestChangesBetweenWindow(t *testing.T) {
	t.Parallel()
	srv, _ := fakeGitLabWith(t, windowed)
	a := newAdapter(t, srv)
	got, err := a.ChangesBetween(context.Background(), "101", winFrom, winTo)
	if err != nil {
		t.Fatal(err)
	}
	var nums []int
	for _, c := range got {
		nums = append(nums, c.Number)
	}
	// 1 open; 2 opened before and merged inside; 5 closed inside; 6 merged
	// before (its later closed_at doesn't bring it back) is out; 3 closed
	// before is out; 4 created after is out.
	if want := []int{1, 2, 5}; len(nums) != 3 || nums[0] != want[0] || nums[1] != want[1] || nums[2] != want[2] {
		t.Fatalf("changes = %v; want %v", nums, want)
	}
	if got[1].State != codehost.ChangeMerged || got[1].Merged.IsZero() || got[1].Ref != "!2" {
		t.Errorf("change 2 = %+v", got[1])
	}
}

func TestRunsBetweenWindowAndBranch(t *testing.T) {
	t.Parallel()
	srv, _ := fakeGitLabWith(t, windowed)
	a := newAdapter(t, srv)
	ctx := context.Background()
	ids := func(rs []codehost.Run) string {
		var s []string
		for _, r := range rs {
			s = append(s, r.ID)
		}
		return strings.Join(s, ",")
	}
	all, err := a.RunsBetween(ctx, "101", "", winFrom, winTo)
	if err != nil || ids(all) != "11,12" {
		t.Errorf("all branches = %q, %v; want 11,12", ids(all), err)
	}
	main, err := a.RunsBetween(ctx, "101", "main", winFrom, winTo)
	if err != nil || ids(main) != "11" || main[0].Kind != codehost.KindCI {
		t.Errorf("main = %q, %v; want 11", ids(main), err)
	}
}

func TestWindowedStopsAtCap(t *testing.T) {
	t.Parallel()
	srv, _ := fakeGitLabWith(t, windowed)
	a := newAdapter(t, srv)
	a.http.MaxItems = 2 // the fake serves two a page, so a third is more than the cap
	ctx := context.Background()
	if _, err := a.ChangesBetween(ctx, "101", winFrom, winTo); err == nil || errors.Is(err, codehost.ErrNotFound) {
		t.Errorf("ChangesBetween over the cap = %v; want an error, not a shortened list", err)
	}
	if _, err := a.RunsBetween(ctx, "101", "", winFrom, winTo); err == nil {
		t.Errorf("RunsBetween over the cap = nil; want an error, not a shortened list")
	}
}

func TestWindowedFailsClosed(t *testing.T) {
	t.Parallel()
	srv, hits := fakeGitLabWith(t, windowed)
	a := newAdapter(t, srv)
	ctx := context.Background()
	for _, id := range []string{"403", "999"} {
		if _, err := a.ChangesBetween(ctx, id, winFrom, winTo); !errors.Is(err, codehost.ErrNotFound) {
			t.Errorf("ChangesBetween(%s) = %v; want ErrNotFound", id, err)
		}
		if _, err := a.RunsBetween(ctx, id, "", winFrom, winTo); !errors.Is(err, codehost.ErrNotFound) {
			t.Errorf("RunsBetween(%s) = %v; want ErrNotFound", id, err)
		}
	}
	before := hits.Load()
	for _, id := range []string{"", "abc", "0", "101/../102"} {
		if _, err := a.ChangesBetween(ctx, id, winFrom, winTo); !errors.Is(err, codehost.ErrNotFound) {
			t.Errorf("ChangesBetween(%q) = %v; want ErrNotFound", id, err)
		}
		if _, err := a.RunsBetween(ctx, id, "", winFrom, winTo); !errors.Is(err, codehost.ErrNotFound) {
			t.Errorf("RunsBetween(%q) = %v; want ErrNotFound", id, err)
		}
	}
	if hits.Load() != before {
		t.Errorf("an ID that isn't one was sent to GitLab")
	}
	bad := map[string]func() error{
		"server error (changes)": func() error { _, err := a.ChangesBetween(ctx, "500", winFrom, winTo); return err },
		"server error (runs)":    func() error { _, err := a.RunsBetween(ctx, "500", "", winFrom, winTo); return err },
		"merged without a time":  func() error { _, err := a.ChangesBetween(ctx, "102", winFrom, winTo); return err },
		"unreadable body":        func() error { _, err := a.RunsBetween(ctx, "103", "", winFrom, winTo); return err },
	}
	for name, f := range bad {
		err := f()
		if err == nil || errors.Is(err, codehost.ErrNotFound) || strings.Contains(err.Error(), token) || strings.Contains(err.Error(), "boom") {
			t.Errorf("%s = %v; want an error without the token or the answer", name, err)
		}
	}
}
