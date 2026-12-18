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
	"github.com/mergepace/mergepace/internal/integration"
)

const queueSHA = "0123456789abcdef0123456789abcdef01234567"

// queueServer answers the pull request read and the GraphQL call; graphql
// writes the answer to the mutation and gets its decoded body.
func queueServer(t *testing.T, graphql func(w http.ResponseWriter, vars map[string]any)) (*Client, *int) {
	t.Helper()
	var mu sync.Mutex
	gql := new(int)
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/pulls/7":
			io.WriteString(w, `{"number":7,"node_id":"PR_node7"}`)
		case r.Method == http.MethodPost && r.URL.Path == "/graphql":
			var in struct {
				Query     string         `json:"query"`
				Variables map[string]any `json:"variables"`
			}
			json.NewDecoder(r.Body).Decode(&in)
			if !strings.Contains(in.Query, "enqueuePullRequest") || !strings.Contains(in.Query, "expectedHeadOid: $head") {
				t.Errorf("query %q isn't the enqueue mutation with expectedHeadOid", in.Query)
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
		Now:       func() time.Time { return time.Date(2026, 11, 24, 12, 10, 0, 0, time.UTC) },
		RepoToken: func(context.Context, string, string) (string, error) { return "tok-secret", nil }}
	return c, gql
}

func TestEnqueueSendsTheExactHead(t *testing.T) {
	t.Parallel()
	var got map[string]any
	c, _ := queueServer(t, func(w http.ResponseWriter, vars map[string]any) {
		got = vars
		io.WriteString(w, `{"data":{"enqueuePullRequest":{"mergeQueueEntry":{"id":"e1"}}}}`)
	})
	if err := c.EnqueuePullRequest(context.Background(), "acme", "app", 7, queueSHA); err != nil {
		t.Fatal(err)
	}
	if got["head"] != queueSHA || got["id"] != "PR_node7" {
		t.Fatalf("variables %v, want the pull request's node ID and head %s", got, queueSHA)
	}
}

func TestEnqueueRefusesToGuessAHead(t *testing.T) {
	t.Parallel()
	c, gql := queueServer(t, func(http.ResponseWriter, map[string]any) {})
	for _, sha := range []string{"", "main", "abc123", strings.ToUpper(queueSHA) + "0"} {
		if err := c.EnqueuePullRequest(context.Background(), "acme", "app", 7, sha); err == nil {
			t.Errorf("head %q: no error", sha)
		}
	}
	if *gql != 0 {
		t.Fatalf("%d GraphQL calls for heads that aren't commits", *gql)
	}
}

func TestEnqueueMovedHeadIsPlain(t *testing.T) {
	t.Parallel()
	c, _ := queueServer(t, func(w http.ResponseWriter, _ map[string]any) {
		io.WriteString(w, `{"data":null,"errors":[{"message":"Head branch was modified. Review and try the merge again."}]}`)
	})
	err := c.EnqueuePullRequest(context.Background(), "acme", "app", 7, queueSHA)
	if !errors.Is(err, ErrHeadMoved) {
		t.Fatalf("err %v, want ErrHeadMoved", err)
	}
	if !strings.Contains(err.Error(), "changed") {
		t.Fatalf("not plain: %q", err)
	}
}

func TestEnqueueRefusalsHaveNoSecrets(t *testing.T) {
	t.Parallel()
	for _, status := range []int{http.StatusForbidden, http.StatusNotFound} {
		c, _ := queueServer(t, func(w http.ResponseWriter, _ map[string]any) {
			w.WriteHeader(status)
			io.WriteString(w, `{"message":"Resource not accessible by integration"}`)
		})
		err := c.EnqueuePullRequest(context.Background(), "acme", "app", 7, queueSHA)
		var he *Error
		if !errors.As(err, &he) || he.Status != status {
			t.Fatalf("status %d: err %v, want a *Error with it", status, err)
		}
		if strings.Contains(err.Error(), "tok-secret") {
			t.Fatalf("the token shows in %q", err)
		}
	}
}

func TestEnqueueIsCountedByCallerAndEndpoint(t *testing.T) {
	t.Parallel()
	c, _ := queueServer(t, func(w http.ResponseWriter, _ map[string]any) {
		io.WriteString(w, `{"data":{"enqueuePullRequest":{"mergeQueueEntry":{"id":"e1"}}}}`)
	})
	ctx := integration.WithCaller(context.Background(), "merge")
	if err := c.EnqueuePullRequest(ctx, "acme", "app", 7, queueSHA); err != nil {
		t.Fatal(err)
	}
	u, _ := c.HourUse(ctx, "acme", "app")
	if u.Calls["merge"] != 2 { // the pull request read and the mutation
		t.Fatalf("calls %v, want 2 for caller merge", u.Calls)
	}
	if u.Endpoints["POST graphql/enqueuePullRequest"] != 1 {
		t.Fatalf("endpoints %v, want the enqueue call under its own name", u.Endpoints)
	}
}

func TestGraphQLURL(t *testing.T) {
	t.Parallel()
	for base, want := range map[string]string{
		"https://api.github.com":      "https://api.github.com/graphql",
		"https://ghe.example/api/v3":  "https://ghe.example/api/graphql",
		"https://ghe.example/api/v3/": "https://ghe.example/api/graphql",
	} {
		if got := (&Client{BaseURL: base}).graphqlURL(); got != want {
			t.Errorf("%s: %s, want %s", base, got, want)
		}
	}
}

func TestEnqueueKeepsTheNodeID(t *testing.T) {
	t.Parallel()
	reads := 0
	c, gql := queueServer(t, func(w http.ResponseWriter, _ map[string]any) {
		io.WriteString(w, `{"data":{}}`)
	})
	inner := c.HTTP
	c.HTTP = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodGet {
			reads++
		}
		return inner.Transport.RoundTrip(r)
	})}
	for i := 0; i < 2; i++ {
		if err := c.EnqueuePullRequest(context.Background(), "acme", "app", 7, queueSHA); err != nil {
			t.Fatal(err)
		}
	}
	if reads != 1 || *gql != 2 {
		t.Fatalf("%d reads and %d mutations, want 1 and 2", reads, *gql)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
