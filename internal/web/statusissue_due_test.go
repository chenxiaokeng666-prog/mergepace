package web

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/duework"
)

// countedFiles counts the reads of a repository's default branch: each
// status issue update starts with one.
type countedFiles struct {
	fakeRepoFiles
	reads *atomic.Int32
}

func (f countedFiles) DefaultHead(ctx context.Context, owner, name string) (string, string, error) {
	f.reads.Add(1)
	return f.fakeRepoFiles.DefaultHead(ctx, owner, name)
}

// statusDueCopy is a requests-mode server copy keeping acme/app's status
// issue, on due work run by sched, that counts its updates in reads.
func statusDueCopy(t *testing.T, reads *atomic.Int32) *Server {
	t.Helper()
	app := &Server{
		Log:          slog.New(slog.DiscardHandler),
		Now:          func() time.Time { return tickNow },
		RepoFiles:    countedFiles{fakeRepoFiles{file: "alerts:\n  issue: true\n", found: true}, reads},
		StatusIssues: fakeIssueWriter{},
		Background:   duework.Requests,
	}
	installedOn(t, app)
	return app
}

func statusDueRuns(t *testing.T, app *Server) int {
	t.Helper()
	rep, err := app.Due.RunDue(context.Background(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, r := range rep.Ran {
		if r.Job == statusIssueJobName {
			n++
		}
	}
	return n
}

// #4914: in requests mode the status issue is a due-work job. With a clock
// that never moves, the repository is read only when the job runs, once,
// and not again while nothing is due.
func TestStatusIssueAsDueWork(t *testing.T) {
	t.Parallel()
	var reads atomic.Int32
	app := statusDueCopy(t, &reads)
	testDue(t, app)
	app.registerStatusIssueJob()
	if reads.Load() != 0 {
		t.Fatal("the repository was read before the job ran")
	}
	if n := statusDueRuns(t, app); n != 1 || reads.Load() != 1 {
		t.Fatalf("first run: %d pairs, %d reads, want 1 and 1", n, reads.Load())
	}
	if n := statusDueRuns(t, app); n != 0 || reads.Load() != 1 {
		t.Fatalf("nothing due: %d pairs, %d reads", n, reads.Load())
	}
}

// #4914: two server copies on one database run due work at once: the
// status issue is updated once per due time, not twice.
func TestStatusIssueDueTwoCopies(t *testing.T) {
	t.Parallel()
	var reads atomic.Int32
	a, b := statusDueCopy(t, &reads), statusDueCopy(t, &reads)
	url := sharedURL(t)
	for i, app := range []*Server{a, b} {
		due, err := duework.New(openShared(t, url), duework.Options{Holder: "copy-" + string(rune('a'+i)), Now: func() time.Time { return tickNow }, Log: slog.New(slog.DiscardHandler)})
		if err != nil {
			t.Fatal(err)
		}
		if err := app.UseDueWork(due); err != nil {
			t.Fatal(err)
		}
		app.registerStatusIssueJob()
	}
	var wg sync.WaitGroup
	ran := make([]int, 2)
	for i, app := range []*Server{a, b} {
		wg.Add(1)
		go func() { defer wg.Done(); ran[i] = statusDueRuns(t, app) }()
	}
	wg.Wait()
	if ran[0]+ran[1] != 1 || reads.Load() != 1 {
		t.Fatalf("runs %v and %d updates, want one", ran, reads.Load())
	}
	if again := statusDueRuns(t, a) + statusDueRuns(t, b); again != 0 || reads.Load() != 1 {
		t.Fatalf("a second round ran %d pairs", again)
	}
}
