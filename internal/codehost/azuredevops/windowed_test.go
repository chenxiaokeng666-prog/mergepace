package azuredevops

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost"
)

var (
	winFrom = time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	winTo   = time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
)

// winPR is a pull request with a creation and closing time.
func winPR(id int, status, created, closed string) map[string]any {
	p := fakePR(id)
	p["status"], p["creationDate"] = status, created
	if closed != "" {
		p["closedDate"] = closed
	}
	return p
}

func winBuild(id int, branch, queued string) map[string]any {
	return map[string]any{"id": id, "status": "completed", "result": "succeeded", "sourceBranch": "refs/heads/" + branch,
		"sourceVersion": sha(id), "queueTime": queued, "definition": map[string]any{"name": "ci"}}
}

// windowFake serves the project's pull requests and builds from the lists
// given, cutting nothing by time itself (the adapter must check the window
// again), and counts the list calls. endless makes every page full.
type windowFake struct {
	prs, builds []any
	endless     bool
	status      int // when set, every list answers this
	calls       int
}

func (f *windowFake) server(t *testing.T) *httptest.Server {
	t.Helper()
	write := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Header.Get("Authorization") == "" || q.Get("api-version") != "7.0" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		p := r.URL.EscapedPath()
		switch {
		case p == "/acme/_apis/git/repositories/"+repoID:
			write(w, map[string]any{"id": repoID, "name": "api", "project": map[string]any{"id": projectID, "name": "Web App"}})
		case strings.HasSuffix(p, "/pullrequests") || strings.HasSuffix(p, "/builds"):
			f.calls++
			if f.status != 0 {
				w.WriteHeader(f.status)
				_, _ = w.Write([]byte(`{"message":"secret-` + token + `"}`))
				return
			}
			items, key := f.prs, "searchCriteria.status"
			if strings.HasSuffix(p, "/builds") {
				items, key = f.builds, "repositoryId"
			}
			if q.Get(key) == "" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if f.endless {
				page := make([]any, pageSize)
				for i := range page {
					page[i] = winBuild(1+i, "main", "2026-11-12T00:00:00Z")
					if key != "repositoryId" {
						page[i] = winPR(1+i, "active", "2026-11-12T00:00:00Z", "")
					}
				}
				if key == "repositoryId" {
					w.Header().Set(continuationHeader, "more")
				}
				write(w, map[string]any{"value": page})
				return
			}
			// Each list holds what it matches: active ones for the active
			// list, the rest for the closed one.
			var out []any
			for _, it := range items {
				m := it.(map[string]any)
				isActive := m["status"] == "active"
				if key == "searchCriteria.status" && (q.Get(key) == "active") != isActive {
					continue
				}
				out = append(out, it)
			}
			skip, _ := strconv.Atoi(q.Get("$skip"))
			write(w, map[string]any{"value": out[min(skip, len(out)):]})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func windowAdapter(t *testing.T, srv *httptest.Server) *Adapter {
	t.Helper()
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	a, err := New(Config{
		ID: "ado-1", BaseURL: srv.URL + "/acme/", IdentityURL: srv.URL + "/vssps/acme",
		Token: func(context.Context) (string, error) { return token, nil },
		TLS:   &tls.Config{RootCAs: pool},
	})
	if err != nil {
		t.Fatal(err)
	}
	a.http.Retries = -1
	return a
}

func TestChangesBetweenCountsWhatWasOpenInTheWindow(t *testing.T) {
	t.Parallel()
	f := &windowFake{prs: []any{
		winPR(1, "completed", "2026-11-05T00:00:00Z", "2026-11-15T00:00:00Z"), // opened before, merged inside
		winPR(2, "abandoned", "2026-11-01T00:00:00Z", "2026-11-05T00:00:00Z"), // closed before the window
		winPR(3, "active", "2026-11-25T00:00:00Z", ""),                        // created after it
		winPR(4, "active", "2026-11-01T00:00:00Z", ""),                        // open the whole time
		winPR(5, "abandoned", "2026-11-12T00:00:00Z", "2026-11-13T00:00:00Z"), // opened and closed inside
		winPR(6, "active", "2026-11-20T00:00:00Z", ""),                        // created exactly at to
	}}
	a := windowAdapter(t, f.server(t))
	got, err := a.ChangesBetween(context.Background(), repoID, winFrom, winTo)
	if err != nil {
		t.Fatal(err)
	}
	var nums []int
	for _, c := range got {
		nums = append(nums, c.Number)
	}
	if len(nums) != 3 || nums[0] != 4 || nums[1] != 1 || nums[2] != 5 {
		t.Errorf("changes = %v; want 4, 1, 5 (open, merged inside, closed inside)", nums)
	}
	if got[1].State != codehost.ChangeMerged || got[2].State != codehost.ChangeClosed {
		t.Errorf("states = %s, %s", got[1].State, got[2].State)
	}
}

func TestChangesBetweenStopsAtThePageCap(t *testing.T) {
	t.Parallel()
	f := &windowFake{endless: true}
	a := windowAdapter(t, f.server(t))
	if _, err := a.ChangesBetween(context.Background(), repoID, winFrom, winTo); !errors.Is(err, errTooBig) {
		t.Errorf("err = %v; want errTooBig", err)
	}
	if f.calls != maxWindowPages {
		t.Errorf("list calls = %d; want the cap, %d", f.calls, maxWindowPages)
	}
}

func TestRunsBetweenKeepsTheWindowAndBranch(t *testing.T) {
	t.Parallel()
	f := &windowFake{builds: []any{
		winBuild(1, "main", "2026-11-12T00:00:00Z"),
		winBuild(2, "main", "2026-11-05T00:00:00Z"),  // before
		winBuild(3, "main", "2026-11-20T00:00:00Z"),  // at to: out
		winBuild(4, "other", "2026-11-13T00:00:00Z"), // another branch
		winBuild(5, "main", "2026-11-10T00:00:00Z"),  // at from: in
	}}
	a := windowAdapter(t, f.server(t))
	ctx := context.Background()
	ids := func(rs []codehost.Run) string {
		var s []string
		for _, r := range rs {
			s = append(s, r.ID)
		}
		return strings.Join(s, ",")
	}
	onMain, err := a.RunsBetween(ctx, repoID, "main", winFrom, winTo)
	if err != nil || ids(onMain) != "1,5" {
		t.Fatalf("main = %q, %v; want 1,5", ids(onMain), err)
	}
	if onMain[0].Created.IsZero() || onMain[0].Kind != codehost.KindCI {
		t.Errorf("run = %+v", onMain[0])
	}
	all, err := a.RunsBetween(ctx, repoID, "", winFrom, winTo)
	if err != nil || ids(all) != "1,4,5" {
		t.Errorf("every branch = %q, %v; want 1,4,5", ids(all), err)
	}
}

func TestRunsBetweenStopsAtThePageCap(t *testing.T) {
	t.Parallel()
	f := &windowFake{endless: true}
	a := windowAdapter(t, f.server(t))
	if _, err := a.RunsBetween(context.Background(), repoID, "", winFrom, winTo); !errors.Is(err, errTooBig) {
		t.Errorf("err = %v; want errTooBig", err)
	}
	if f.calls != maxWindowPages {
		t.Errorf("list calls = %d; want %d", f.calls, maxWindowPages)
	}
}

func TestWindowedReadsFailClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	t.Run("refused", func(t *testing.T) {
		t.Parallel()
		f := &windowFake{status: http.StatusInternalServerError}
		a := windowAdapter(t, f.server(t))
		_, err := a.ChangesBetween(ctx, repoID, winFrom, winTo)
		_, err2 := a.RunsBetween(ctx, repoID, "main", winFrom, winTo)
		for _, e := range []error{err, err2} {
			if e == nil || strings.Contains(e.Error(), token) {
				t.Errorf("err = %v; want an error without the token", e)
			}
		}
	})
	t.Run("unreadable", func(t *testing.T) {
		t.Parallel()
		f := &windowFake{
			prs:    []any{winPR(1, "completed", "2026-11-12T00:00:00Z", "")}, // closed with no time
			builds: []any{winBuild(1, "main", "")},                           // no queue time
		}
		a := windowAdapter(t, f.server(t))
		if _, err := a.ChangesBetween(ctx, repoID, winFrom, winTo); !errors.Is(err, errAnswer) {
			t.Errorf("changes err = %v; want errAnswer", err)
		}
		if _, err := a.RunsBetween(ctx, repoID, "", winFrom, winTo); !errors.Is(err, errAnswer) {
			t.Errorf("runs err = %v; want errAnswer", err)
		}
	})
	t.Run("not a repository", func(t *testing.T) {
		t.Parallel()
		a := windowAdapter(t, (&windowFake{}).server(t))
		for _, id := range []string{"", "../x"} {
			if _, err := a.ChangesBetween(ctx, id, winFrom, winTo); !errors.Is(err, codehost.ErrNotFound) {
				t.Errorf("changes(%q) = %v", id, err)
			}
			if _, err := a.RunsBetween(ctx, id, "", winFrom, winTo); !errors.Is(err, codehost.ErrNotFound) {
				t.Errorf("runs(%q) = %v", id, err)
			}
		}
		if _, err := a.RunsBetween(ctx, repoID, "refs/heads/x", winFrom, winTo); !errors.Is(err, codehost.ErrNotFound) {
			t.Errorf("runs on a full ref = %v", err)
		}
	})
}
