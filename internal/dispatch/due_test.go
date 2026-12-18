package dispatch

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/duework"
	"github.com/mergepace/mergepace/internal/launcher"
)

// requestsHarness is a harness in requests mode whose clock never moves:
// the jobs are given the time they run at, as the scheduler does.
func requestsHarness(t *testing.T) (*harness, map[string]duework.Job, *wakeLog) {
	t.Helper()
	h := newHarness(t)
	h.addLauncher("l-builder00001", "acme/app", launcher.RoleBuilder)
	h.freeTask()
	w := &wakeLog{}
	h.runner.Background = duework.Requests
	h.runner.Wake = w.add
	h.runner.KickDelay = 30 * time.Second
	jobs := map[string]duework.Job{}
	for _, j := range h.runner.DueJobs(func(context.Context) []string { return []string{"acme/app", "ACME/app"} }) {
		jobs[j.Name] = j
	}
	return h, jobs, w
}

type wakeLog struct {
	mu  sync.Mutex
	got []string
}

func (w *wakeLog) add(job, repo string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.got = append(w.got, job+" "+repo)
}

func (w *wakeLog) has(s string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, g := range w.got {
		if g == s {
			return true
		}
	}
	return false
}

func TestDueJobsListEachRepositoryOnce(t *testing.T) {
	t.Parallel()
	_, jobs, _ := requestsHarness(t)
	for _, name := range []string{JobBackstop, JobLaunch, JobUsage} {
		j, ok := jobs[name]
		if !ok {
			t.Fatalf("no job %s", name)
		}
		repos, err := j.Repos(context.Background())
		if err != nil || len(repos) != 1 || repos[0] != "acme/app" {
			t.Fatalf("%s repos = %v, %v; want [acme/app]", name, repos, err)
		}
	}
}

func TestRequestsModeBackstopRunsOnlyWhenItsJobRuns(t *testing.T) {
	t.Parallel()
	h, jobs, _ := requestsHarness(t)
	now := h.clock.Now()
	h.runner.touch("acme/app", false)
	if n := h.calls.Load(); n != 0 || len(h.kind.Calls()) != 0 {
		t.Fatalf("something ran before a job did: %d reads", n)
	}
	next, err := jobs[JobBackstop].Run(context.Background(), "acme/app", now)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(h.kind.Calls()); n != 1 {
		t.Fatalf("the backstop job made %d starts, want 1", n)
	}
	if !next.After(now) {
		t.Fatalf("next = %v, want after %v (its repository's pace)", next, now)
	}
	// Run again with the same clock: not due yet, so it reads nothing.
	reads := h.calls.Load()
	next2, err := jobs[JobBackstop].Run(context.Background(), "acme/app", now)
	if err != nil || h.calls.Load() != reads || !next2.After(now) {
		t.Fatalf("a second run before its pace read again (%d reads, next %v, %v)", h.calls.Load()-reads, next2, err)
	}
}

func TestRequestsModeBackstopStopsWhenQuietAndVisitStartsIt(t *testing.T) {
	t.Parallel()
	h, jobs, w := requestsHarness(t)
	h.facts = RepoFacts{}
	now := h.clock.Now()
	h.runner.touch("acme/app", false)
	if _, err := jobs[JobBackstop].Run(context.Background(), "acme/app", now); err != nil {
		t.Fatal(err)
	}
	late := now.Add(StopAfter + time.Hour)
	next, err := jobs[JobBackstop].Run(context.Background(), "acme/app", late)
	if err != nil || !next.IsZero() {
		t.Fatalf("a repository quiet for StopAfter has next %v, %v; want zero (stopped)", next, err)
	}
	// A visit while stopped asks for a run through the launch job.
	h.clock.Add(StopAfter + time.Hour)
	h.runner.Visited("acme/app")
	if !w.has(JobLaunch + " acme/app") {
		t.Fatalf("a visit didn't wake the launch job: %v", w.got)
	}
}

func TestRequestsModeDelayedLaunchIsADueTimeNotATimer(t *testing.T) {
	t.Parallel()
	h, jobs, w := requestsHarness(t)
	now := h.clock.Now()
	h.runner.Kick("acme/app")
	h.runner.Kick("ACME/app")
	if !w.has(JobLaunch + " acme/app") {
		t.Fatalf("a kick didn't wake the launch job: %v", w.got)
	}
	// Not yet due: nothing runs, and the job says when it is due.
	next, err := jobs[JobLaunch].Run(context.Background(), "acme/app", now)
	if err != nil || !next.Equal(now.Add(30*time.Second)) {
		t.Fatalf("next = %v, %v; want %v", next, err, now.Add(30*time.Second))
	}
	if h.calls.Load() != 0 {
		t.Fatal("a delayed launch ran before it was due")
	}
	// Due: it runs once, and nothing is left.
	next, err = jobs[JobLaunch].Run(context.Background(), "acme/app", now.Add(30*time.Second))
	if err != nil || !next.IsZero() {
		t.Fatalf("next = %v, %v; want zero", next, err)
	}
	if n := len(h.kind.Calls()); n != 1 {
		t.Fatalf("the delayed launch made %d starts, want 1", n)
	}
	if _, err := jobs[JobLaunch].Run(context.Background(), "acme/app", now.Add(time.Hour)); err != nil || len(h.kind.Calls()) != 1 {
		t.Fatalf("a launch that already ran ran again: %v", err)
	}
}

func TestRequestsModeUsageResetFiresOnlyWhenItsJobRuns(t *testing.T) {
	t.Parallel()
	h, jobs, w := requestsHarness(t)
	now := h.clock.Now()
	at := now.Add(time.Hour)
	h.runner.wakeAt("acme/app", at, now)
	if !w.has(JobUsage + " acme/app") {
		t.Fatalf("a wake-up didn't wake the usage job: %v", w.got)
	}
	if h.runner.wakes["acme/app"].timer != nil {
		t.Fatal("requests mode started a timer for a wake-up")
	}
	next, err := jobs[JobUsage].Run(context.Background(), "acme/app", now)
	if err != nil || next.Before(at) || h.calls.Load() != 0 {
		t.Fatalf("before the reset: next %v, %d reads, %v", next, h.calls.Load(), err)
	}
	next, err = jobs[JobUsage].Run(context.Background(), "acme/app", next)
	if err != nil || !next.IsZero() {
		t.Fatalf("after the reset: next %v, %v", next, err)
	}
	if n := len(h.kind.Calls()); n != 1 {
		t.Fatalf("the usage job made %d starts, want 1", n)
	}
}

func TestRequestsModeLoopStartsNothing(t *testing.T) {
	t.Parallel()
	h, _, _ := requestsHarness(t)
	done := make(chan struct{})
	go func() {
		h.runner.Loop(context.Background(), func(context.Context) []string { return []string{"acme/app"} })
		close(done)
	}()
	<-done // returns at once, without waiting for a context to end
	h.runner.Kick("acme/app")
	if h.calls.Load() != 0 {
		t.Fatal("a kick ran something in requests mode")
	}
}

func TestRequestsModeKeepsNoLockBetweenRuns(t *testing.T) {
	t.Parallel()
	h, jobs, _ := requestsHarness(t)
	h.runner.touch("acme/app", false)
	if _, err := jobs[JobBackstop].Run(context.Background(), "acme/app", h.clock.Now()); err != nil {
		t.Fatal(err)
	}
	h.runner.mu.Lock()
	defer h.runner.mu.Unlock()
	if len(h.runner.kept) != 0 {
		t.Fatalf("%d locks kept in requests mode", len(h.runner.kept))
	}
}
