package web

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/deploy"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/github"
)

// flowEvents is app's recorded events of kind, not written yet (no
// database here), oldest first.
func flowEvents(app *Server, kind string) []events.Event {
	all, _ := app.Events.Pending()
	var out []events.Event
	for _, e := range all {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

// #6464: a pull request the merge gate holds because another one in its
// folder goes first records folder_wait "on" once, with the folder and the
// one ahead; decided again without that wait, it records "off" once.
func TestFolderWaitRecorded(t *testing.T) {
	t.Parallel()
	app, h := approvedSite(t, true)
	clock := &fakeClock{t: time.Date(2026, 12, 12, 7, 0, 0, 0, time.UTC)}
	app.Now = clock.Now
	answer := func(pr int, dirs ...string) *mergeAnswer {
		a := &mergeAnswer{Repo: "acme/app", PR: pr, Head: "abc123def4567890", base: "main", baseSHA: "base123", dirs: dirs}
		a.Allowed = true
		return a
	}
	if a := answer(41, "internal/web"); app.freshHold(a, false) {
		t.Fatalf("first: %+v", a)
	}
	if got := flowEvents(app, events.FolderWait); len(got) != 0 {
		t.Fatalf("let through, yet a wait: %+v", got)
	}
	if !app.freshHold(answer(43, "internal/web", "docs"), false) {
		t.Fatal("the second in the folder wasn't held")
	}
	clock.Add(time.Minute)
	if !app.freshHold(answer(43, "internal/web", "docs"), false) {
		t.Fatal("asked again: not held")
	}
	got := flowEvents(app, events.FolderWait)
	if len(got) != 1 || got[0].PR != 43 || got[0].Detail != "abc123def456 41 internal/web on" ||
		!got[0].At.Equal(time.Date(2026, 12, 12, 7, 0, 0, 0, time.UTC)) {
		t.Fatalf("on: %+v", got)
	}
	// Another folder goes at once: no wait.
	if app.freshHold(answer(44, "internal/route"), false) {
		t.Fatal("another folder waited")
	}
	// #41 merges and main moves under #43: held for that now, so the folder
	// wait ended.
	app.Events.Add(events.Event{At: app.Now(), Repo: "acme/app", Kind: events.PRMerged, PR: 41})
	h.mu.Lock()
	h.compare = `{"status":"ahead","ahead_by":1,"commits":[{"sha":"4141414141414141"}],"files":[{"filename":"internal/web/a.go"}]}`
	h.mu.Unlock()
	clock.Add(time.Minute)
	if b := answer(43, "internal/web"); !app.freshHold(b, false) || b.brake != "Waiting: main moved under this pull request" {
		t.Fatalf("after #41 merged: %+v", b)
	}
	app.freshHold(answer(43, "internal/web"), false)
	got = flowEvents(app, events.FolderWait)
	if len(got) != 2 || got[1].Detail != "abc123def456 41 internal/web off" || !got[1].At.Equal(clock.Now()) {
		t.Fatalf("off: %+v", got)
	}
}

// #6464: a train built records train_formed with its number and size,
// once; a train that can't be built records train_skipped with why; a pull
// request that could join a train while trains are off records
// train_skipped once an hour for the same reason.
func TestTrainFormedAndSkippedRecorded(t *testing.T) {
	t.Parallel()
	app, ops, _, _ := trainSite(t)
	clock := &fakeClock{t: time.Date(2026, 12, 12, 7, 10, 0, 0, time.UTC)}
	app.Now = clock.Now
	ready(app, 1, 2)
	got := flowEvents(app, events.TrainFormed)
	if len(got) != 1 || got[0].Detail != "1 2" || !got[0].At.Equal(clock.Now()) {
		t.Fatalf("formed: %+v", got)
	}
	app.noteTrainFormed("acme/app", 1, 2) // another copy's word on the same train
	if got := flowEvents(app, events.TrainFormed); len(got) != 1 {
		t.Fatalf("formed twice: %+v", got)
	}
	if got := flowEvents(app, events.TrainSkipped); len(got) != 0 {
		t.Fatalf("skipped while one formed: %+v", got)
	}

	other, ops2, _, _ := trainSite(t)
	other.Now = clock.Now
	ops2.mu.Lock()
	ops2.base = "" // the base branch can't be built on
	ops2.mu.Unlock()
	ready(other, 1, 2)
	if got := flowEvents(other, events.TrainSkipped); len(got) != 1 || got[0].Detail != events.TrainSkipNotBuilt {
		t.Fatalf("not built: %+v", got)
	}

	ctx := context.Background()
	ans := mergeAnswer{Repo: "acme/app", PR: 3, Head: trainSHA("3"), wasAllowed: true, brake: "Waiting: the base branch moved"}
	app.trainNoteHeld("acme/app", 3, ans.Head, ans.brake)
	ops.mu.Lock()
	ops.on = false
	ops.mu.Unlock()
	for range 3 {
		if app.trainCandidate(ctx, ans) {
			t.Fatal("a candidate while trains are off")
		}
	}
	got = flowEvents(app, events.TrainSkipped)
	if len(got) != 1 || got[0].Detail != events.TrainSkipUpToDate {
		t.Fatalf("off: %+v", got)
	}
	clock.Add(time.Hour)
	app.trainCandidate(ctx, ans)
	if got := flowEvents(app, events.TrainSkipped); len(got) != 2 {
		t.Fatalf("an hour later: %+v", got)
	}
}

// #6464: the default branch's newest commit seen deployed records deployed
// once, with the commit and the deploy's time; reads after it record
// nothing more.
func TestDeployedRecorded(t *testing.T) {
	t.Parallel()
	_, app, _, _ := signedInMergeSite(t)
	facts := &deployFacts{}
	files := &deployFiles{head: "aaa1111bbb2222ccc"}
	host := &deployReads{}
	app.Deploys, app.RepoFiles, app.deployHost = facts, files, host
	clock := &fakeClock{t: time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)}
	app.Now = clock.Now
	ctx := context.Background()
	host.passed = clock.Now()
	if err := app.checkDeploy(ctx, "acme/app"); err != nil {
		t.Fatal(err)
	}
	if got := flowEvents(app, events.Deployed); len(got) != 0 {
		t.Fatalf("not deployed yet: %+v", got)
	}
	at := clock.Now().Add(5 * time.Minute)
	host.mu.Lock()
	host.seen = []deploy.Seen{{Commit: "aaa1111bbb2222ccc", At: at, Done: true, OK: true}}
	host.mu.Unlock()
	for range 2 {
		clock.Add(10 * time.Minute)
		if err := app.checkDeploy(ctx, "acme/app"); err != nil {
			t.Fatal(err)
		}
	}
	got := flowEvents(app, events.Deployed)
	if len(got) != 1 || got[0].Detail != "aaa1111bbb22" || !got[0].At.Equal(at) {
		t.Fatalf("deployed: %+v", got)
	}
}

// #6464: a workflow job that started records how long its run waited for a
// test machine, once per run and attempt; a queued job, or one skipped,
// records nothing.
func TestTestQueuedRecorded(t *testing.T) {
	t.Parallel()
	app, _ := checkSite(t, "", "")
	created := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	started := created.Add(90 * time.Second)
	later := started.Add(time.Minute)
	app.noteTestQueued("acme/app", github.CIJob{ID: 1, RunID: 7, RunAttempt: 1, Status: "queued", CreatedAt: created, StartedAt: &created})
	app.noteTestQueued("acme/app", github.CIJob{ID: 2, RunID: 7, RunAttempt: 1, Status: "completed", Conclusion: "skipped", CreatedAt: created, StartedAt: &created})
	if got := flowEvents(app, events.TestQueued); len(got) != 0 {
		t.Fatalf("not started: %+v", got)
	}
	app.noteTestQueued("acme/app", github.CIJob{ID: 3, RunID: 7, RunAttempt: 1, Status: "in_progress", CreatedAt: created, StartedAt: &started})
	app.noteTestQueued("acme/app", github.CIJob{ID: 4, RunID: 7, RunAttempt: 1, Status: "in_progress", CreatedAt: created, StartedAt: &later})
	app.noteTestQueued("acme/app", github.CIJob{ID: 5, RunID: 7, RunAttempt: 2, Status: "completed", Conclusion: "success", CreatedAt: later, StartedAt: &later})
	got := flowEvents(app, events.TestQueued)
	if len(got) != 2 || got[0].Detail != "7 1 90" || !got[0].At.Equal(started) || got[1].Detail != "7 2 0" {
		t.Fatalf("queued: %+v", got)
	}
	// From a workflow_job delivery.
	app.noteCIEvent(context.Background(), "workflow_job", "acme/app",
		[]byte(`{"workflow_job":{"id":9,"run_id":8,"run_attempt":1,"status":"in_progress","created_at":"2026-12-12T10:00:00Z","started_at":"2026-12-12T10:03:00Z"}}`))
	if got := flowEvents(app, events.TestQueued); len(got) != 3 || got[2].Detail != "8 1 180" {
		t.Fatalf("from a delivery: %+v", got)
	}
}
