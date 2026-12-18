package web

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost"
	"github.com/mergepace/mergepace/internal/github"
)

// reporterHost is a code host that takes the merge check: it records every
// check posted and answers err.
type reporterHost struct {
	codehost.Host
	mu      sync.Mutex
	err     error
	repos   int
	posted  []codehost.Check
	headSHA []string
	ids     []string
}

func (h *reporterHost) Repo(_ context.Context, path string) (codehost.Repo, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.repos++
	return codehost.Repo{ID: "r-" + path, Path: path}, nil
}

func (h *reporterHost) ReportCheck(_ context.Context, repoID, sha string, c codehost.Check) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.posted, h.headSHA, h.ids = append(h.posted, c), append(h.headSHA, sha), append(h.ids, repoID)
	return h.err
}

func runOf(status, conclusion, title string) github.CheckRun {
	run := github.CheckRun{Name: CheckName, HeadSHA: "abc123", Status: status, Conclusion: conclusion, DetailsURL: "https://mp/why"}
	run.Output.Title, run.Output.Summary = title, "S"
	return run
}

// Every state of the check reaches the code host's reporter with its
// state, title, summary and link; a state the core doesn't know fails.
func TestMergeCheckReachesTheReporter(t *testing.T) {
	t.Parallel()
	app, _ := checkSite(t, "", "")
	h := &reporterHost{}
	app.RevertHost = h
	for _, tc := range []struct {
		run  github.CheckRun
		want codehost.CheckState
	}{
		{runOf("completed", "success", "ok"), codehost.CheckPass},
		{runOf("completed", "failure", "no"), codehost.CheckFail},
		{runOf("in_progress", "", "wait"), codehost.CheckPending},
		{runOf("completed", "neutral", "watch"), codehost.CheckNeutral},
		{runOf("completed", "weird", "?"), codehost.CheckFail},
		{runOf("in_progress", "success", "?"), codehost.CheckFail},
		{runOf("", "", "?"), codehost.CheckFail},
	} {
		if err := app.postMergeCheck(context.Background(), "acme/app", tc.run, false); err != nil {
			t.Fatalf("%+v: %v", tc.run, err)
		}
		got := h.posted[len(h.posted)-1]
		if got.State != tc.want || got.Title != tc.run.Output.Title || got.Summary != "S" || got.URL != "https://mp/why" {
			t.Errorf("%s/%s: reporter got %+v, want state %q", tc.run.Status, tc.run.Conclusion, got, tc.want)
		}
		if h.headSHA[len(h.headSHA)-1] != "abc123" || h.ids[len(h.ids)-1] != "r-acme/app" {
			t.Errorf("posted on %q of %q", h.headSHA[len(h.headSHA)-1], h.ids[len(h.ids)-1])
		}
	}
	if h.repos != 1 {
		t.Errorf("the repository was read %d times, want once", h.repos)
	}
}

// A host that can't report a check posts nothing and says so with
// codehost.ErrUnsupported.
func TestMergeCheckWithoutReporterPostsNothing(t *testing.T) {
	t.Parallel()
	app, h := checkSite(t, "", "")
	app.RevertHost = noRevertHost{}
	for range 2 {
		if err := app.postMergeCheck(context.Background(), "acme/app", runOf("completed", "success", "ok"), false); !errors.Is(err, codehost.ErrUnsupported) {
			t.Fatalf("got %v, want ErrUnsupported", err)
		}
	}
	if wait, res := app.postCheck(context.Background(), "acme/app", 42, 0, false); wait != 0 || res != checkNotTried {
		t.Errorf("postCheck = %v, %v; want nothing tried", wait, res)
	}
	if err := app.holdOne(context.Background(), postedCheck{repo: "acme/app", pr: 42, head: "abc123"}, false, app.Now()); !errors.Is(err, errChecksOff) {
		t.Errorf("hold = %v, want errChecksOff", err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, w := range h.writes {
		t.Errorf("wrote %s", w)
	}
}

// A refused check turns checks off for the repository; a gone repository
// is told apart (and read twice first); other errors are tried again.
func TestMergeCheckErrorsAreTold(t *testing.T) {
	t.Parallel()
	app, _ := checkSite(t, "", "")
	h := &reporterHost{err: &codehost.RefusedError{Message: "no"}}
	app.RevertHost = h
	err := app.postMergeCheck(context.Background(), "acme/app", runOf("completed", "success", "ok"), false)
	if !checkRefused(err) || repoGone(err) {
		t.Errorf("refused = %v (refused %v, gone %v)", err, checkRefused(err), repoGone(err))
	}
	h.err = codehost.ErrNotFound
	h.repos = 0
	err = app.postMergeCheck(context.Background(), "acme/app", runOf("completed", "success", "ok"), false)
	if !repoGone(err) || checkRefused(err) {
		t.Errorf("gone = %v", err)
	}
	if h.repos != 1 {
		t.Errorf("a not-found read the repository %d more times, want 1", h.repos)
	}
	h.err = errors.New("down")
	if err := app.postMergeCheck(context.Background(), "acme/app", runOf("completed", "success", "ok"), false); repoGone(err) || checkRefused(err) {
		t.Errorf("a plain error = %v", err)
	}
}

// On GitHub the check run is the same as before: a new run (POST) of
// the same status, conclusion and title on the same commit (the adapter's
// own test checks the name, link and summary).
func TestMergeCheckOnGitHubIsTheSameRun(t *testing.T) {
	t.Parallel()
	app, h := checkSite(t, "", "")
	run := runOf("completed", "failure", "The merge rules don't allow merging this")
	if err := app.postMergeCheck(context.Background(), "acme/app", run, false); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.posted) != 1 || h.posted[0] != "POST completed failure The merge rules don't allow merging this" || h.postedOn[0] != "abc123" {
		t.Errorf("GitHub got %v on %v", h.posted, h.postedOn)
	}
}

// A refused check on GitHub ("not accessible by integration") is a refusal,
// not a gone repository.
func TestMergeCheckRefusedOnGitHub(t *testing.T) {
	t.Parallel()
	app, _, _ := refusedSetup(t)
	if !app.checkOff("acme/app") {
		t.Fatal("a refused check didn't turn checks off")
	}
}

// The hold ("the rules changed") reaches the reporter as a pending check,
// written without reading the earlier one.
func TestHoldReachesTheReporter(t *testing.T) {
	t.Parallel()
	app, _ := checkSite(t, "", "")
	h := &reporterHost{}
	app.RevertHost = h
	if err := app.holdOne(context.Background(), postedCheck{repo: "acme/app", pr: 42, head: "abc123"}, false, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if len(h.posted) != 1 || h.posted[0].State != codehost.CheckPending || h.posted[0].Title != rulesChangedTitle || !h.posted[0].Fresh || h.headSHA[0] != "abc123" {
		t.Errorf("reporter got %+v on %v", h.posted, h.headSHA)
	}
}
