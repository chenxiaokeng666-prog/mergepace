package github

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
)

// namedChecksHost answers the head's check runs as given (name, app ID,
// conclusion) and no commit status.
func namedChecksHost(t *testing.T, runs [][3]string) *Client {
	t.Helper()
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/check-runs"):
			var out []string
			for _, run := range runs {
				out = append(out, fmt.Sprintf(`{"name":%q,"status":"completed","conclusion":%q,"completed_at":"2026-12-13T21:00:00Z","app":{"id":%s,"slug":"github-actions"}}`, run[0], run[2], run[1]))
			}
			fmt.Fprintf(w, `{"total_count":%d,"check_runs":[%s]}`, len(out), strings.Join(out, ","))
		case strings.HasSuffix(r.URL.Path, "/status"):
			fmt.Fprint(w, `{"state":"pending","total_count":0}`)
		default:
			http.NotFound(w, r)
		}
	}))
	return &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
}

// #6574: a duplicate run of the same workflow, cancelled by its concurrency
// group while its twin passed on the same commit, doesn't make CI stopped.
func TestCommitCIPassedTwinOutweighsCancelled(t *testing.T) {
	for _, tc := range []struct {
		name string
		runs [][3]string
		want string
	}{
		{"cancelled then passed", [][3]string{{"test (all)", "15368", "cancelled"}, {"test (all)", "15368", "success"}}, ChecksPassing},
		{"passed then cancelled", [][3]string{{"test (all)", "15368", "success"}, {"test (all)", "15368", "cancelled"}}, ChecksPassing},
		{"only cancelled", [][3]string{{"test (all)", "15368", "cancelled"}}, ChecksStopped},
		{"another name passed", [][3]string{{"lint", "15368", "success"}, {"test (all)", "15368", "cancelled"}}, ChecksStopped},
		{"same name, another app passed", [][3]string{{"test (all)", "15368", "cancelled"}, {"test (all)", "999", "success"}}, ChecksStopped},
		{"stale twin", [][3]string{{"test (all)", "15368", "stale"}, {"test (all)", "15368", "success"}}, ChecksPassing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := namedChecksHost(t, tc.runs)
			got, err := c.CommitChecks(context.Background(), "o", "r", "abc", "", 0)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
