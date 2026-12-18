package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
)

// deployHost answers the reads the deploy fact makes; status, when set,
// is every answer's status instead.
func deployHost(t *testing.T, status int) (*Client, *[]string) {
	t.Helper()
	var asked []string
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.RequestURI())
		if status != 0 {
			http.Error(w, `{"message":"Resource not accessible by integration"}`, status)
			return
		}
		switch r.URL.Path {
		case "/repos/o/r/deployments":
			fmt.Fprint(w, `[{"id":7,"sha":"abc1234","ref":"main","environment":"production","created_at":"2026-11-19T09:00:00Z"}]`)
		case "/repos/o/r/deployments/7/statuses":
			fmt.Fprint(w, `[{"state":"success","environment_url":"https://app.example.com","created_at":"2026-11-19T09:05:00Z"}]`)
		case "/repos/o/r/deployments/8/statuses":
			fmt.Fprint(w, `[]`)
		case "/repos/o/r/actions/workflows/deploy.yml/runs", "/repos/o/r/actions/runs":
			fmt.Fprint(w, `{"workflow_runs":[{"id":1,"name":"Deploy","path":".github/workflows/deploy.yml","head_sha":"abc1234","status":"completed","conclusion":"success"}]}`)
		case "/repos/o/r/commits/abc1234/status":
			fmt.Fprint(w, `{"sha":"abc1234","statuses":[{"id":3,"state":"success","context":"jenkins"}]}`)
		case "/repos/o/r/commits/abc1234/check-runs":
			fmt.Fprint(w, `{"check_runs":[{"id":4,"name":"build","status":"completed","conclusion":"success","app":{"slug":"github-actions"}},{"id":5,"name":"Mergepace merge rules","status":"completed","conclusion":"failure","app":{"slug":"mp"}},{"id":6,"name":"buildkite","status":"in_progress","app":{"slug":"bk"}}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	return &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}, &asked
}

func TestDeploymentReads(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c, asked := deployHost(t, 0)
	ds, err := c.Deployments(ctx, "o", "r", "", "", 500)
	if err != nil || len(ds) != 1 || ds[0].ID != 7 || ds[0].SHA != "abc1234" || ds[0].Ref != "main" || ds[0].Environment != "production" || ds[0].CreatedAt.IsZero() {
		t.Fatalf("deployments: %+v %v", ds, err)
	}
	st, found, err := c.DeploymentState(ctx, "o", "r", 7)
	if err != nil || !found || st.State != "success" || st.EnvironmentURL != "https://app.example.com" {
		t.Fatalf("status: %+v %v %v", st, found, err)
	}
	if _, found, err := c.DeploymentState(ctx, "o", "r", 8); found || err != nil {
		t.Fatalf("no status yet: %v %v", found, err)
	}
	runs, err := c.WorkflowRuns(ctx, "o", "r", "deploy.yml", "main", 20)
	if err != nil || len(runs) != 1 || runs[0].Path != ".github/workflows/deploy.yml" || runs[0].HeadSHA != "abc1234" {
		t.Fatalf("workflow runs: %+v %v", runs, err)
	}
	if ds, err := c.Deployments(ctx, "o", "r", "abc1234", "refs/heads/main", 5); err != nil || len(ds) != 1 {
		t.Fatalf("deployments by commit and ref: %+v %v", ds, err)
	}
	if runs, err := c.CommitRuns(ctx, "o", "r", "abc1234", 50); err != nil || len(runs) != 1 {
		t.Fatalf("commit runs: %+v %v", runs, err)
	}
	// Other CI only: Actions' check runs and Mergepace's own are left out.
	res, err := c.CommitResults(ctx, "o", "r", "abc1234", "Mergepace merge rules")
	if err != nil || len(res) != 2 || res[0].Name != "jenkins" || res[0].Conclusion != "success" || res[1].Name != "buildkite" || res[1].Conclusion != "" {
		t.Fatalf("commit results: %+v %v", res, err)
	}
	want := []string{
		"/repos/o/r/deployments?per_page=100",
		"/repos/o/r/deployments/7/statuses?per_page=1",
		"/repos/o/r/deployments/8/statuses?per_page=1",
		"/repos/o/r/actions/workflows/deploy.yml/runs?branch=main&per_page=20",
		"/repos/o/r/deployments?per_page=5&sha=abc1234&ref=refs%2Fheads%2Fmain",
		"/repos/o/r/actions/runs?head_sha=abc1234&per_page=50",
	}
	if got := strings.Join((*asked)[:6], "\n"); got != strings.Join(want, "\n") {
		t.Fatalf("asked:\n%s", got)
	}
}

// A repository whose deployments or Actions Mergepace may not read has
// nothing to see: an empty answer, not an error. Bad names are refused
// before any read.
func TestDeploymentReadsWithoutAccess(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c, asked := deployHost(t, http.StatusForbidden)
	if ds, err := c.Deployments(ctx, "o", "r", "", "", 10); err != nil || ds != nil {
		t.Fatalf("deployments: %v %v", ds, err)
	}
	if _, found, err := c.DeploymentState(ctx, "o", "r", 7); err != nil || found {
		t.Fatalf("status: %v %v", found, err)
	}
	if runs, err := c.WorkflowRuns(ctx, "o", "r", "deploy.yml", "main", 10); err != nil || runs != nil {
		t.Fatalf("workflow runs: %v %v", runs, err)
	}
	if runs, err := c.CommitRuns(ctx, "o", "r", "abc1234", 10); err != nil || runs != nil {
		t.Fatalf("commit runs: %v %v", runs, err)
	}
	n := len(*asked)
	if _, err := c.WorkflowRuns(ctx, "o", "r", "../x.yml", "main", 10); err == nil {
		t.Fatal("a path as the workflow was read")
	}
	if _, err := c.CommitRuns(ctx, "o", "r", "main&x=1", 10); err == nil {
		t.Fatal("not a commit was read")
	}
	if _, err := c.CommitResults(ctx, "o", "r", "", ""); err == nil {
		t.Fatal("no commit was read")
	}
	if len(*asked) != n {
		t.Fatalf("refused names were read: %v", (*asked)[n:])
	}
	// Other errors are errors.
	c2, _ := deployHost(t, http.StatusInternalServerError)
	if _, err := c2.Deployments(ctx, "o", "r", "", "", 10); err == nil {
		t.Fatal("a server error was nothing")
	}
}

// #3500: the deploy fact's WorkflowRuns and CommitRuns answer from the
// runs kept from workflow run events, with no call, while they arrive;
// GitHub is read before the first fill, when events stop, when the fill
// is an hour old, when the kept runs can't be read, and when a run still
// going has shown nothing for EventsFresh (fail closed).
func TestDeployRunsFromEvents(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	const sha, other = "abc1234abc1234abc1234abc1234abc1234abc12", "def5678def5678def5678def5678def5678def56"
	run := func(id int64, path, branch, head string, m int) Run {
		at := t0.Add(time.Duration(m) * time.Minute)
		return Run{ID: id, RunAttempt: 1, Name: "x", Path: path, HeadBranch: branch, HeadSHA: head, Event: "push",
			Status: "completed", Conclusion: "success", CreatedAt: at, UpdatedAt: at}
	}
	var (
		mu    sync.Mutex
		runs  []Run // newest first
		calls int
	)
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		var out []Run
		for _, run := range runs {
			switch r.URL.Path {
			case "/repos/o/r/actions/workflows/deploy.yml/runs":
				if run.Path != ".github/workflows/deploy.yml" || run.HeadBranch != r.URL.Query().Get("branch") {
					continue
				}
			case "/repos/o/r/actions/runs":
				if run.HeadSHA != r.URL.Query().Get("head_sha") {
					continue
				}
			default:
				http.NotFound(w, r)
				return
			}
			out = append(out, run)
		}
		json.NewEncoder(w).Encode(map[string]any{"workflow_runs": out})
	}))
	defer srv.Close()
	count := func() int { mu.Lock(); defer mu.Unlock(); return calls }
	setRuns := func(rs ...Run) { mu.Lock(); defer mu.Unlock(); runs = rs }
	var now atomic.Int64
	now.Store(t0.UnixNano())
	clock := func() time.Time { return time.Unix(0, now.Load()).UTC() }
	advance := func(d time.Duration) { now.Add(int64(d)) }
	feed := &memFeed{}
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv), Now: clock}
	c.KeepRuns(feed)
	ctx := context.Background()
	ids := func(rs []Run) []int64 {
		var out []int64
		for _, r := range rs {
			out = append(out, r.ID)
		}
		return out
	}
	check := func(what string, calls int, wantWF, wantCR []int64) {
		t.Helper()
		wf, err := c.WorkflowRuns(ctx, "o", "r", "deploy.yml", "main", 5)
		if err != nil || !reflect.DeepEqual(ids(wf), wantWF) {
			t.Fatalf("%s: WorkflowRuns = %v, %v; want %v", what, ids(wf), err, wantWF)
		}
		cr, err := c.CommitRuns(ctx, "o", "r", sha, 5)
		if err != nil || !reflect.DeepEqual(ids(cr), wantCR) {
			t.Fatalf("%s: CommitRuns = %v, %v; want %v", what, ids(cr), err, wantCR)
		}
		if got := count(); got != calls {
			t.Fatalf("%s: calls = %d, want %d", what, got, calls)
		}
	}
	deploy, ci := ".github/workflows/deploy.yml", ".github/workflows/ci.yml"
	setRuns(run(1, deploy, "main", sha, -5))

	// Before any fill: GitHub is read, once for each, and fills the feed.
	_ = c.NoteRunEvent(ctx, "o", "r", run(1, deploy, "main", sha, -5))
	check("first read", 2, []int64{1}, []int64{1})

	// Events arrive: a new deploy run on main, a CI run of the same
	// commit, another branch's deploy run: no call.
	advance(time.Minute)
	for _, r := range []Run{run(2, deploy, "main", sha, 1), run(3, ci, "main", sha, 2), run(4, deploy, "other", other, 1)} {
		if err := c.NoteRunEvent(ctx, "o", "r", r); err != nil {
			t.Fatal(err)
		}
	}
	check("events arriving", 2, []int64{2, 1}, []int64{3, 2, 1})

	// Events stop for EventsFresh: GitHub is read (the backstop).
	setRuns(run(3, ci, "main", sha, 2), run(2, deploy, "main", sha, 1), run(1, deploy, "main", sha, -5))
	advance(EventsFresh)
	check("events stopped", 4, []int64{2, 1}, []int64{3, 2, 1})

	// The fill is an hour old: GitHub is read once more, even while
	// events arrive.
	advance(feedFillEvery)
	_ = c.NoteRunEvent(ctx, "o", "r", run(4, deploy, "other", other, 1))
	check("fill an hour old", 6, []int64{2, 1}, []int64{3, 2, 1})

	// A deploy run still going that has shown nothing for EventsFresh:
	// GitHub is read even while other events arrive (fail closed), and
	// its failure is seen.
	going := run(5, deploy, "main", sha, 0)
	going.CreatedAt, going.UpdatedAt, going.Status, going.Conclusion = clock(), clock(), "in_progress", ""
	_ = c.NoteRunEvent(ctx, "o", "r", going)
	check("running run, live", 6, []int64{5, 2, 1}, []int64{5, 3, 2, 1})
	advance(EventsFresh)
	_ = c.NoteRunEvent(ctx, "o", "r", run(4, deploy, "other", other, 1))
	done := going
	done.Status, done.Conclusion, done.UpdatedAt = "completed", "failure", clock()
	setRuns(done, run(3, ci, "main", sha, 2), run(2, deploy, "main", sha, 1), run(1, deploy, "main", sha, -5))
	// (WorkflowRuns reads GitHub, which fills the run's end; CommitRuns
	// then reads it from the feed.)
	check("quiet running run", 7, []int64{5, 2, 1}, []int64{5, 3, 2, 1})
	if wf, _ := c.WorkflowRuns(ctx, "o", "r", "deploy.yml", "main", 1); len(wf) != 1 || wf[0].Conclusion != "failure" || count() != 7 {
		t.Fatalf("after the backstop = %+v (calls %d), want run 5 failed from the feed", wf, count())
	}

	// The kept runs can't be read: GitHub is.
	feed.mu.Lock()
	feed.fail = true
	feed.mu.Unlock()
	check("feed down", 9, []int64{5, 2, 1}, []int64{5, 3, 2, 1})
}
