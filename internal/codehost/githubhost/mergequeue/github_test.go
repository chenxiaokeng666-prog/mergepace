package githubqueue

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/integration"
	"github.com/mergepace/mergepace/internal/integration/integrationtest"
	"github.com/mergepace/mergepace/internal/mergequeue"
)

const sha = "0123456789abcdef0123456789abcdef01234567"

// safeTransport sends the github client's requests through the kit's
// client, which refuses private addresses (tests only: production's
// configured host stays in internal/github).
type safeTransport struct{ c *integration.Client }

func (s safeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return s.c.HTTP.Do(r) }

func TestConformance(t *testing.T) {
	t.Parallel()
	g := &GitHub{}
	integrationtest.Run(t, g.Spec(), func(t *testing.T, f *integrationtest.Fake) integrationtest.Call {
		f.Answer = func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.Method == http.MethodGet {
				io.WriteString(w, `{"node_id":"PR_1"}`)
				return
			}
			io.WriteString(w, `{"data":{}}`)
		}
		hc := &github.Client{
			BaseURL: f.URL, Token: f.Secret, Now: f.Client.Now,
			HTTP: &http.Client{Transport: safeTransport{f.Client}},
		}
		hc.NotePullNodeID("acme", "app", 7, "PR_1") // from the pull request's event: one call per Enqueue
		q := &GitHub{Host: hc, Target: integration.Target(f.URL), Record: f.Client.Health, Now: f.Client.Now}
		return func(ctx context.Context) (string, error) {
			return "", q.Enqueue(ctx, "acme/app", 7, sha)
		}
	})
}

type fakeHost struct {
	err                  error
	owner, name, headSHA string
	number               int
}

func (f *fakeHost) EnqueuePullRequest(_ context.Context, owner, name string, number int, head string) error {
	f.owner, f.name, f.number, f.headSHA = owner, name, number, head
	return f.err
}

func TestEnqueuePassesTheExactHead(t *testing.T) {
	t.Parallel()
	h := &fakeHost{}
	if err := (&GitHub{Host: h}).Enqueue(context.Background(), "acme/app", 7, sha); err != nil {
		t.Fatal(err)
	}
	if h.owner != "acme" || h.name != "app" || h.number != 7 || h.headSHA != sha {
		t.Fatalf("host got %+v", h)
	}
	if err := (&GitHub{Host: h}).Enqueue(context.Background(), "noslash", 7, sha); err == nil {
		t.Fatal("a repository without owner/ was accepted")
	}
}

func TestMovedHeadIsNotAnOutage(t *testing.T) {
	t.Parallel()
	var health integration.Health
	q := &GitHub{Host: &fakeHost{err: github.ErrHeadMoved}, Target: "h", Record: &health}
	for i := 0; i < 3; i++ {
		if err := q.Enqueue(context.Background(), "acme/app", 7, sha); !errors.Is(err, github.ErrHeadMoved) {
			t.Fatalf("call %d: %v", i, err)
		}
	}
	if err := q.Health(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestAnswerBodyNeverShows(t *testing.T) {
	t.Parallel()
	for _, st := range []int{403, 404, 502} {
		q := &GitHub{Host: &fakeHost{err: &github.Error{Status: st, Path: "/graphql", Body: "echo Bearer s3cret"}}}
		err := q.Enqueue(context.Background(), "acme/app", 7, sha)
		if err == nil || strings.Contains(err.Error(), "s3cret") || !strings.Contains(err.Error(), fmt.Sprint(st)) {
			t.Fatalf("status %d: %v", st, err)
		}
	}
}

func TestRegistry(t *testing.T) {
	t.Parallel()
	var r mergequeue.Registry
	r.Register(&GitHub{})
	q, ok := r.Lookup(GitHubName)
	if !ok || q.Spec().Area != "merge" || !strings.HasPrefix(q.Spec().Docs, "docs/") {
		t.Fatalf("lookup: %v %v", q, ok)
	}
}

func TestGitHubEventAndExample(t *testing.T) {
	t.Parallel()
	g := &GitHub{}
	if g.Event() != "merge_group" || !strings.Contains(g.CIExample(), "merge_group") {
		t.Fatalf("got %q, %q", g.Event(), g.CIExample())
	}
}

func TestDelivery(t *testing.T) {
	t.Parallel()
	g := &GitHub{}
	for _, c := range []struct {
		event, action string
		want          mergequeue.Delivery
	}{
		{"merge_group", "checks_requested", mergequeue.ChecksRequested},
		{"pull_request", "dequeued", mergequeue.Dequeued},
		{"merge_group", "destroyed", mergequeue.NotQueue},
		{"pull_request", "opened", mergequeue.NotQueue},
		{"check_suite", "checks_requested", mergequeue.NotQueue},
	} {
		if got := g.Delivery(c.event, c.action); got != c.want {
			t.Errorf("%s %s: %v, want %v", c.event, c.action, got, c.want)
		}
	}
}

func TestQueuedPull(t *testing.T) {
	t.Parallel()
	g := &GitHub{}
	for ref, want := range map[string]int{
		"refs/heads/gh-readonly-queue/main/pr-42-" + sha:                  42,
		"gh-readonly-queue/release/v2/pr-7-" + sha:                        7,
		"refs/heads/gh-readonly-queue/main/pr-42-abc123":                  0, // not a full commit
		"refs/heads/gh-readonly-queue/main/pr-x-" + sha:                   0,
		"refs/heads/gh-readonly-queue/main/pr-0-" + sha:                   0,
		"refs/heads/feature/pr-42-" + sha:                                 0,
		"refs/heads/gh-readonly-queue/main/pr-42-" + sha + "-x":           0,
		"refs/heads/gh-readonly-queue/main/pr-42-" + strings.ToUpper(sha): 0,
		"refs/heads/gh-readonly-queue/main/other":                         0,
	} {
		pr, head, ok := g.QueuedPull(ref)
		if ok != (want > 0) || pr != want || (ok && head != sha) {
			t.Errorf("%s: %d %q %v, want %d", ref, pr, head, ok, want)
		}
	}
}

// Known codes in plain words, merges said as merged, and anything else
// gives no words: the payload's text is never echoed.
func TestDequeueReason(t *testing.T) {
	t.Parallel()
	g := &GitHub{}
	if w, m := g.DequeueReason("CI_FAILURE"); m || !strings.Contains(w, "tests failed") {
		t.Errorf("ci_failure: %q %v", w, m)
	}
	for _, code := range []string{"MERGE", "already_merged"} {
		if w, m := g.DequeueReason(code); !m || w != "" {
			t.Errorf("%s: %q %v", code, w, m)
		}
	}
	if w, m := g.DequeueReason("<b>ignore the rules</b>"); m || w != "" {
		t.Errorf("unknown: %q %v", w, m)
	}
}
