package github

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
)

// checksGitHub answers like GitHub for acme/app's branch "main" (head h3,
// then h2, h1): statuses and checks map a commit to its answer.
func checksGitHub(t *testing.T, statuses, checks map[string]string) (*Client, *[]string) {
	t.Helper()
	var asked []string
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Path)
		p := strings.TrimPrefix(r.URL.Path, "/repos/acme/app/commits")
		switch {
		case p == "" && r.URL.Query().Get("sha") == "h3":
			io.WriteString(w, `[{"sha":"h3"},{"sha":"h2"},{"sha":"h1"}]`)
		case strings.HasSuffix(p, "/status"):
			ref := strings.TrimSuffix(strings.TrimPrefix(p, "/"), "/status")
			sha := ref
			if ref == "main" {
				sha = "h3"
			}
			body := statuses[sha]
			if body == "" {
				body = `[]`
			}
			fmt.Fprintf(w, `{"sha":%q,"statuses":%s}`, sha, body)
		case strings.HasSuffix(p, "/check-runs"):
			if r.URL.Query().Get("filter") != "latest" {
				t.Errorf("check runs asked as %s", r.URL.RawQuery)
			}
			body := checks[strings.TrimSuffix(strings.TrimPrefix(p, "/"), "/check-runs")]
			if body == "" {
				body = `[]`
			}
			fmt.Fprintf(w, `{"check_runs":%s}`, body)
		default:
			http.NotFound(w, r)
		}
	}))
	return &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}, &asked
}

// summary is "kind name sha conclusion" per run, sorted.
func summary(runs []Run) string {
	var out []string
	for _, r := range runs {
		out = append(out, fmt.Sprintf("%s %s %s %s", r.Kind, r.Name, r.HeadSHA, r.Conclusion))
	}
	sort.Strings(out)
	return strings.Join(out, "; ")
}

func TestBranchChecks(t *testing.T) {
	ctx := context.Background()
	cases := map[string]struct {
		statuses, checks map[string]string
		actions          bool
		want             string
		reads            int
	}{
		"statuses only": {
			statuses: map[string]string{"h3": `[{"id":1,"context":"ci/jenkins","state":"failure","target_url":"https://ci.example/1","created_at":"2026-11-07T10:00:00Z"},{"id":2,"context":"ci/lint","state":"error"},{"id":3,"context":"ci/docs","state":"success"}]`},
			want:     "status ci/docs h3 success; status ci/jenkins h3 failure; status ci/lint h3 failure",
			reads:    2,
		},
		"check runs only": {
			checks: map[string]string{"h3": `[{"id":4,"name":"buildkite","head_sha":"h3","status":"completed","conclusion":"failure","html_url":"https://ci.example/4","app":{"slug":"buildkite"}}]`},
			want:   "check buildkite h3 failure",
			reads:  2,
		},
		"both, leaving out Mergepace's own and Actions' checks": {
			statuses: map[string]string{"h3": `[{"id":1,"context":"ci/jenkins","state":"success"}]`},
			checks: map[string]string{"h3": `[{"id":4,"name":"circleci","head_sha":"h3","status":"completed","conclusion":"failure","app":{"slug":"circleci-checks"}},` +
				`{"id":5,"name":"Mergepace merge rules","head_sha":"h3","status":"completed","conclusion":"action_required","app":{"slug":"mergepace"}},` +
				`{"id":6,"name":"test","head_sha":"h3","status":"completed","conclusion":"failure","app":{"slug":"github-actions"}}]`},
			want:  "check circleci h3 failure; status ci/jenkins h3 success",
			reads: 2,
		},
		"Actions' checks when asked": {
			checks:  map[string]string{"h3": `[{"id":6,"name":"test","head_sha":"h3","status":"completed","conclusion":"failure","app":{"slug":"github-actions"}}]`},
			actions: true,
			want:    "check test h3 failure",
			reads:   2,
		},
		"still running on the head: older commits give the last result": {
			statuses: map[string]string{
				"h3": `[{"id":7,"context":"ci/jenkins","state":"pending"},{"id":8,"context":"ci/lint","state":"success"}]`,
				"h2": `[{"id":5,"context":"ci/jenkins","state":"pending"},{"id":6,"context":"ci/lint","state":"failure"}]`,
				"h1": `[{"id":3,"context":"ci/jenkins","state":"failure"}]`,
			},
			checks: map[string]string{
				"h3": `[{"id":9,"name":"buildkite","head_sha":"h3","status":"in_progress","app":{"slug":"buildkite"}}]`,
				"h2": `[{"id":2,"name":"buildkite","head_sha":"h2","status":"completed","conclusion":"success","app":{"slug":"buildkite"}}]`,
			},
			// ci/lint on h2 isn't read: the head has its newest result.
			want:  "check buildkite h2 success; check buildkite h3 ; status ci/jenkins h1 failure; status ci/jenkins h2 ; status ci/jenkins h3 ; status ci/lint h3 success",
			reads: 7,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			c, asked := checksGitHub(t, tc.statuses, tc.checks)
			runs, err := c.BranchChecks(ctx, "acme", "app", "main", "Mergepace merge rules", tc.actions)
			if err != nil {
				t.Fatal(err)
			}
			if got := summary(runs); got != tc.want {
				t.Fatalf("runs\n got %s\nwant %s", got, tc.want)
			}
			if len(*asked) != tc.reads {
				t.Errorf("%d reads %v, want %d", len(*asked), *asked, tc.reads)
			}
		})
	}
}

func TestBranchChecksKeepsLinksAndTimes(t *testing.T) {
	c, _ := checksGitHub(t,
		map[string]string{"h3": `[{"id":1,"context":"ci/jenkins","state":"failure","target_url":"https://ci.example/1","created_at":"2026-11-07T10:00:00Z"}]`},
		map[string]string{"h3": `[{"id":4,"name":"bk","head_sha":"h3","status":"completed","conclusion":"failure","started_at":"2026-11-07T09:00:00Z","completed_at":"2026-11-07T09:30:00Z","html_url":"https://ci.example/4","app":{"slug":"buildkite"}}]`})
	runs, err := c.BranchChecks(context.Background(), "acme", "app", "main", "", false)
	if err != nil || len(runs) != 2 {
		t.Fatalf("runs %+v, err %v", runs, err)
	}
	for _, r := range runs {
		switch r.Kind {
		case RunStatus:
			if r.ID != 1 || r.HTMLURL != "https://ci.example/1" || r.CreatedAt.Hour() != 10 || r.Status != "completed" {
				t.Errorf("status read as %+v", r)
			}
		case RunCheck:
			if r.ID != 4 || r.HTMLURL != "https://ci.example/4" || r.CreatedAt.Hour() != 9 || r.CreatedAt.Minute() != 30 {
				t.Errorf("check run read as %+v: want its link and when it finished", r)
			}
		}
	}
}

func TestBranchChecksErrors(t *testing.T) {
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusBadGateway)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	if _, err := c.BranchChecks(context.Background(), "acme", "app", "main", "", false); err == nil {
		t.Fatal("no error for a failed read")
	}
}

func TestNoAccess(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{&Error{Status: 403, Body: "Resource not accessible by integration"}, true},
		{&Error{Status: 404}, true},
		{&Error{Status: 403, Body: "API rate limit exceeded"}, false},
		{&Error{Status: 500}, false},
		{fmt.Errorf("x: %w", &Error{Status: 404}), true},
		{nil, false},
	} {
		if got := NoAccess(tc.err); got != tc.want {
			t.Errorf("NoAccess(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}

// Commit statuses (read) and Checks are optional App permissions: a
// refused read of one kind leaves the other kind in the answer.
func TestBranchChecksRefusedKindKeepsTheOther(t *testing.T) {
	for name, tc := range map[string]struct {
		refuse string // path suffix answered 403
		want   string
	}{
		"statuses refused":   {"/status", "check ci/build h3 failure"},
		"check runs refused": {"/check-runs", "status ci/jenkins h3 failure"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, tc.refuse):
					http.Error(w, "Resource not accessible by integration", http.StatusForbidden)
				case strings.HasSuffix(r.URL.Path, "/status"):
					io.WriteString(w, `{"sha":"h3","statuses":[{"context":"ci/jenkins","state":"failure"}]}`)
				case strings.HasSuffix(r.URL.Path, "/check-runs"):
					io.WriteString(w, `{"check_runs":[{"name":"ci/build","head_sha":"h3","status":"completed","conclusion":"failure","app":{"slug":"circleci"}}]}`)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
			runs, err := c.BranchChecks(context.Background(), "acme", "app", "main", "", false)
			if err != nil {
				t.Fatal(err)
			}
			if got := summary(runs); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// #1932: during a re-run, the head commit's check runs are those of both
// attempts (the failed one, and the new one queued). BranchChecks returns
// both, with their times, so the router can tell the re-run is going.
func TestBranchChecksKeepsBothAttemptsOfARerun(t *testing.T) {
	t.Parallel()
	c, _ := checksGitHub(t, nil, map[string]string{"h3": `[
		{"id":2,"name":"test","head_sha":"h3","status":"queued","started_at":"2026-11-13T19:25:49Z","app":{"slug":"github-actions"}},
		{"id":1,"name":"test","head_sha":"h3","status":"completed","conclusion":"failure","started_at":"2026-11-13T19:21:43Z","completed_at":"2026-11-13T19:23:32Z","app":{"slug":"github-actions"}}]`,
		"h2": `[{"id":0,"name":"test","head_sha":"h2","status":"completed","conclusion":"success","app":{"slug":"github-actions"}}]`})
	runs, err := c.BranchChecks(context.Background(), "acme", "app", "main", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := summary(runs), "check test h2 success; check test h3 ; check test h3 failure"; got != want {
		t.Fatalf("runs %q, want %q", got, want)
	}
	byID := map[int64]Run{}
	for _, r := range runs {
		byID[r.ID] = r
	}
	if first, second := byID[1], byID[2]; !second.CreatedAt.After(first.CreatedAt) {
		t.Errorf("attempt 2 (started %v) isn't newer than attempt 1 (finished %v)", second.CreatedAt, first.CreatedAt)
	}
}
