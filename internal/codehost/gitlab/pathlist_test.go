package gitlab

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost"
)

func TestChangedPaths(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	var query atomic.Value
	srv, _ := fakeGitLabWith(t, func(w http.ResponseWriter, r *http.Request, p string) bool {
		if !strings.HasSuffix(p, "/diffs") {
			return false
		}
		calls.Add(1)
		query.Store(r.URL.RawQuery)
		switch p {
		case "/projects/101/merge_requests/7/diffs":
			w.Header().Set("Content-Type", "application/json")
			// A next-page link: it must not be followed.
			w.Header().Set("Link", `<https://`+r.Host+r.URL.Path+`?page=2>; rel="next"`)
			_, _ = w.Write([]byte(`[{"old_path":"a.go","new_path":"a.go"},{"old_path":"old/name.go","new_path":"new/name.go"},{"old_path":"a.go","new_path":"a.go"}]`))
		case "/projects/101/merge_requests/8/diffs":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[]`))
		case "/projects/101/merge_requests/9/diffs":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"not":"a list"`))
		case "/projects/101/merge_requests/10/diffs":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
		return true
	})
	a := newAdapter(t, srv)
	ctx := context.Background()

	got, err := a.ChangedPaths(ctx, "101", 7)
	if err != nil || !slices.Equal(got, []string{"a.go", "new/name.go", "old/name.go"}) {
		t.Errorf("ChangedPaths(7) = %v, %v; want both names of the rename, each once", got, err)
	}
	if calls.Load() != 1 {
		t.Errorf("ChangedPaths made %d reads; want exactly 1", calls.Load())
	}
	if q, _ := query.Load().(string); !strings.Contains(q, "per_page=100") {
		t.Errorf("query = %q; want the largest page size", q)
	}

	if got, err := a.ChangedPaths(ctx, "101", 8); err != nil || got == nil || len(got) != 0 {
		t.Errorf("ChangedPaths of a change with no files = %v, %v; want an empty list and no error", got, err)
	}
	for _, n := range []int{9, 10} {
		if got, err := a.ChangedPaths(ctx, "101", n); err == nil || got != nil {
			t.Errorf("ChangedPaths(%d) = %v, %v; want an error and no list", n, got, err)
		}
	}
	if _, err := a.ChangedPaths(ctx, "101", 404); !errors.Is(err, codehost.ErrNotFound) {
		t.Errorf("ChangedPaths of a missing change = %v; want ErrNotFound", err)
	}
	if _, err := a.ChangedPaths(ctx, "403", 7); !errors.Is(err, codehost.ErrNotFound) {
		t.Errorf("ChangedPaths without access = %v; want ErrNotFound", err)
	}
	before := calls.Load()
	for _, c := range []struct {
		id string
		n  int
	}{{"abc", 7}, {"101", 0}, {"101", -1}} {
		if _, err := a.ChangedPaths(ctx, c.id, c.n); !errors.Is(err, codehost.ErrNotFound) {
			t.Errorf("ChangedPaths(%q, %d) = %v; want ErrNotFound", c.id, c.n, err)
		}
	}
	if calls.Load() != before {
		t.Errorf("an ID that isn't one was sent to GitLab")
	}
}
