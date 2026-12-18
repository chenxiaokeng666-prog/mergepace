package web

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/ghapp"
)

// SettleChecks waits for a due check to end, and leaves one that is due
// later alone.
func TestSettleChecksWaitsForDueChecks(t *testing.T) {
	t.Parallel()

	_, app, _ := mergeSite(t)
	app.App = ghapp.New(99, testAppKey(t), "http://unused.invalid")
	app.NoStartupChecks = true
	now := time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { return now }
	started := make(chan struct{})
	release := make(chan struct{})
	app.LockChecks(func(ctx context.Context, repo string, pr int) (func(), bool, error) {
		close(started)
		<-release
		return nil, false, nil // another copy has it: not decided here
	})

	ctx, cancel := context.WithCancel(context.Background())
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		app.StartChecks(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-returned
		app.waitBackground()
	})
	app.WaitChecksLoop(ctx)

	// A check due later doesn't hold it.
	app.putFrom(checkJob{repo: "acme/app", pr: 7, at: now.Add(time.Hour)}, false, false)
	if err := app.SettleChecks(ctx); err != nil {
		t.Fatal(err)
	}

	// A due check does, until it has been tried.
	app.putFrom(checkJob{repo: "acme/app", pr: 42, at: now}, false, false)
	settled := make(chan error, 1)
	go func() { settled <- app.SettleChecks(ctx) }()
	<-started
	select {
	case err := <-settled:
		t.Fatalf("settled while a check was running: %v", err)
	default:
	}
	// Not letting it end again: the busy retry is later than now.
	close(release)
	if err := <-settled; err != nil {
		t.Fatal(err)
	}
}

// A commit lookup that is running (it holds a slot) or waiting for a slot
// is work the loop hasn't finished: it reads the code host and queues the
// checks it finds. Settling before it ends moved its calls between the
// simulator's windows, so one seed gave different reports.
func TestSettleChecksWaitsForCommitLookups(t *testing.T) {
	t.Parallel()

	_, app, _ := mergeSite(t)
	app.App = ghapp.New(99, testAppKey(t), "http://unused.invalid")
	app.NoStartupChecks = true
	app.Now = func() time.Time { return time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC) }
	ctx, cancel := context.WithCancel(context.Background())
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		app.StartChecks(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-returned
		app.waitBackground()
	})
	app.WaitChecksLoop(ctx)

	// busyError settles with a context that has already ended: a busy loop
	// answers with its error, an idle one with nil.
	busyError := func() error {
		done, stop := context.WithCancel(ctx)
		stop()
		return app.SettleChecks(done)
	}
	q := app.queue()

	q.lookups <- struct{}{} // a lookup is running
	if err := busyError(); err != context.Canceled {
		t.Fatalf("settled while a commit lookup was running: %v", err)
	}
	<-q.lookups

	q.mu.Lock()
	q.waiting = append(q.waiting, waitingLookup{key: "acme/app@abc", repo: "acme/app", sha: "abc"})
	q.mu.Unlock()
	if err := busyError(); err != context.Canceled {
		t.Fatalf("settled while a commit lookup waited for a slot: %v", err)
	}
	q.mu.Lock()
	q.waiting = nil
	q.mu.Unlock()

	if err := app.SettleChecks(ctx); err != nil {
		t.Fatalf("not settled with nothing left to do: %v", err)
	}
}

// A brake recheck (mainTurned, started in the background) reads the code
// host too: SettleChecks waits for it, or its calls fall in this window or
// the next and one seed gives different reports (#4598).
func TestSettleChecksWaitsForBrakeRechecks(t *testing.T) {
	t.Parallel()

	_, app, _ := mergeSite(t)
	app.App = ghapp.New(99, testAppKey(t), "http://unused.invalid")
	app.NoStartupChecks = true
	app.Now = func() time.Time { return time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC) }
	ctx, cancel := context.WithCancel(context.Background())
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		app.StartChecks(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-returned
		app.waitBackground()
	})
	app.WaitChecksLoop(ctx)

	q := app.queue()
	q.mu.Lock()
	q.brakes++ // a brake recheck is running
	q.mu.Unlock()
	done, stop := context.WithCancel(ctx)
	stop()
	if err := app.SettleChecks(done); err != context.Canceled {
		t.Fatalf("settled while a brake recheck was running: %v", err)
	}
	q.mu.Lock()
	q.brakes--
	q.mu.Unlock()
	if err := app.SettleChecks(ctx); err != nil {
		t.Fatalf("not settled with nothing left to do: %v", err)
	}
}
