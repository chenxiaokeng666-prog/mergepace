package github

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
)

// revertServer answers the pull request read (pullJSON) and the GraphQL
// call; graphql writes the answer and gets the decoded variables.
func revertServer(t *testing.T, pullJSON string, graphql func(w http.ResponseWriter, vars map[string]any)) (*Client, *int) {
	t.Helper()
	var mu sync.Mutex
	gql := new(int)
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/pulls/7":
			io.WriteString(w, pullJSON)
		case r.Method == http.MethodPost && r.URL.Path == "/graphql":
			var in struct {
				Query     string         `json:"query"`
				Variables map[string]any `json:"variables"`
			}
			json.NewDecoder(r.Body).Decode(&in)
			if !strings.Contains(in.Query, "revertPullRequest(input:") {
				t.Errorf("query %q isn't the revert mutation", in.Query)
			}
			mu.Lock()
			*gql++
			mu.Unlock()
			graphql(w, in.Variables)
		default:
			http.NotFound(w, r)
		}
	}))
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv),
		Now:       func() time.Time { return time.Date(2026, 11, 26, 12, 10, 0, 0, time.UTC) },
		RepoToken: func(context.Context, string, string) (string, error) { return "tok-secret", nil }}
	return c, gql
}

const mergedPull = `{"number":7,"node_id":"PR_node7","merged_at":"2026-11-26T10:00:00Z"}`

func TestRevertSendsTheNodeIDTitleAndBody(t *testing.T) {
	t.Parallel()
	var got map[string]any
	c, _ := revertServer(t, mergedPull, func(w http.ResponseWriter, vars map[string]any) {
		got = vars
		io.WriteString(w, `{"data":{"revertPullRequest":{"revertPullRequest":{"number":9,"title":"Revert x","headRefName":"revert-7","baseRefName":"main"}}}}`)
	})
	pr, err := c.RevertPullRequest(context.Background(), "acme", "app", 7, "Undo #7", "Undoes #7")
	if err != nil {
		t.Fatal(err)
	}
	if got["id"] != "PR_node7" || got["title"] != "Undo #7" || got["body"] != "Undoes #7" {
		t.Fatalf("variables %v, want the node ID, title and body", got)
	}
	if pr.Number != 9 || pr.Head.Ref != "revert-7" || pr.BaseRef != "main" || pr.State != "open" || pr.Base.Repo.FullName != "acme/app" {
		t.Fatalf("pull request = %+v", pr)
	}
}

func TestRevertFailsClosedWithoutALeak(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, pull string
		gql        func(w http.ResponseWriter, vars map[string]any)
		calls      int
		notMerged  bool
	}{
		{"not merged", `{"number":7,"node_id":"PR_node7"}`, nil, 0, true},
		{"no node ID", `{"number":7,"merged_at":"2026-11-26T10:00:00Z"}`, nil, 0, false},
		{"refused in the answer", mergedPull, func(w http.ResponseWriter, _ map[string]any) {
			io.WriteString(w, `{"errors":[{"message":"Resource not accessible by integration"}]}`)
		}, 1, false},
		{"refused by status", mergedPull, func(w http.ResponseWriter, _ map[string]any) {
			http.Error(w, "forbidden", http.StatusForbidden)
		}, 1, false},
		{"unreadable answer", mergedPull, func(w http.ResponseWriter, _ map[string]any) { io.WriteString(w, `not json`) }, 1, false},
		{"no pull request in the answer", mergedPull, func(w http.ResponseWriter, _ map[string]any) {
			io.WriteString(w, `{"data":{"revertPullRequest":{"revertPullRequest":null}}}`)
		}, 1, false},
		{"unreadable pull request", `nope`, nil, 0, false},
	}
	for _, tc := range tests {
		gql := tc.gql
		if gql == nil {
			gql = func(http.ResponseWriter, map[string]any) { t.Errorf("%s: the mutation was sent", tc.name) }
		}
		c, calls := revertServer(t, tc.pull, gql)
		_, err := c.RevertPullRequest(context.Background(), "acme", "app", 7, "t", "b")
		if err == nil {
			t.Errorf("%s: no error", tc.name)
			continue
		}
		if strings.Contains(err.Error(), "tok-secret") {
			t.Errorf("%s: the error holds the token: %v", tc.name, err)
		}
		if errors.Is(err, ErrNotMerged) != tc.notMerged {
			t.Errorf("%s: ErrNotMerged = %v, want %v", tc.name, !tc.notMerged, tc.notMerged)
		}
		if *calls != tc.calls {
			t.Errorf("%s: %d GraphQL calls, want %d", tc.name, *calls, tc.calls)
		}
	}
}

func TestRevertNeedsATitleAndARepository(t *testing.T) {
	t.Parallel()
	c, calls := revertServer(t, mergedPull, func(http.ResponseWriter, map[string]any) {})
	if _, err := c.RevertPullRequest(context.Background(), "acme", "app", 7, "  ", "b"); err == nil {
		t.Error("an empty title was accepted")
	}
	if _, err := c.RevertPullRequest(context.Background(), "ac me", "app", 7, "t", "b"); err == nil {
		t.Error("a bad repository was accepted")
	}
	if *calls != 0 {
		t.Errorf("%d calls", *calls)
	}
}
