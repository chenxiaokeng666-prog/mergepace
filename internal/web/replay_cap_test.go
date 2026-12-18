package web

import (
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/replay"
)

// readingFiles reports whether job id shows its numbers (Done) and is still
// reading its changed files.
func readingFiles(app *Server, id string) bool {
	app.mu.Lock()
	defer app.mu.Unlock()
	j := app.jobs[id]
	return j != nil && j.Done && j.files && j.Report != nil && j.Report.FilesPending
}

// A report shows its numbers (Done) before its changed files are read, the
// longest part of the read: it must keep its replay slot until the files are
// read too, or MaxRunning stops bounding the heavy reads.
func TestReplayCapHoldsWhileChangedFilesAreRead(t *testing.T) {
	t.Parallel()

	release := make(chan struct{})
	gh := slowFilesGitHub(t, release)
	defer gh.Close()
	app := newReplayApp(t, gh)
	at := time.Now().UTC()
	app.Now = func() time.Time { return at } // fake clock: no time passes
	app.MaxRunning, app.MaxKept = 2, 1

	a := &job{ID: "a", Repo: "acme/app", Days: 7, Started: at}
	b := &job{ID: "b", Repo: "acme/app", Days: 3, Started: at}
	for _, j := range []*job{a, b} {
		if !app.addJob(j) {
			t.Fatalf("job %s refused under the cap", j.ID)
		}
		go app.run(j)
	}
	waitUntil(t, "both jobs to show numbers and read files", func() bool {
		return readingFiles(app, "a") && readingFiles(app, "b")
	})

	app.mu.Lock()
	running := app.runningJobsLocked()
	_, keptA := app.jobs["a"]
	_, keptB := app.jobs["b"]
	app.mu.Unlock()
	if running != 2 {
		t.Errorf("running = %d while both read files, want 2", running)
	}
	if !keptA || !keptB {
		t.Error("a job reading its files was forgotten (MaxKept)")
	}
	if app.addJob(&job{ID: "c", Repo: "acme/other", Days: 7, Started: at}) {
		t.Error("a third job started while two read their changed files (MaxRunning 2)")
	}
	// Background refreshes are refused too.
	app.mu.Lock()
	app.jobs["old"] = &job{ID: "old", Repo: "acme/old", Days: 7, Started: at.Add(-24 * time.Hour), Done: true, Report: &replay.Report{}}
	app.mu.Unlock()
	if n := app.RefreshReplays(0, 5); n != 0 {
		t.Errorf("refresh started %d reads while the cap was full", n)
	}

	close(release)
	waitUntil(t, "the files reads to end", func() bool {
		app.mu.Lock()
		defer app.mu.Unlock()
		return app.runningJobsLocked() == 0
	})
	for _, id := range []string{"a", "b"} {
		if _, rep := jobState(app, id); rep == nil || rep.FilesPending {
			t.Errorf("job %s: files still pending after its read ended", id)
		}
	}
	if !app.addJob(&job{ID: "c", Repo: "acme/other", Days: 7, Started: at, Done: true}) {
		t.Error("a job was refused after the files reads ended")
	}
}

// Without the files flag a Done job counts as finished, as before.
func TestReplayCapCountsFinishedJobsOut(t *testing.T) {
	t.Parallel()
	app := &Server{jobs: map[string]*job{
		"done":   {ID: "done", Done: true},
		"files":  {ID: "files", Done: true, files: true},
		"run":    {ID: "run"},
		"remote": {ID: "remote", remote: true, files: true},
	}}
	app.mu.Lock()
	defer app.mu.Unlock()
	if n := app.runningJobsLocked(); n != 2 {
		t.Errorf("running = %d, want 2 (the one reading and the one reading files)", n)
	}
}
