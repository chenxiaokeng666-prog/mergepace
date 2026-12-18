package web

import (
	"context"
	"runtime"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/ghapp"
)

// A check that is running when the context ends has finished before
// StartChecks returns (#4070).
func TestStartChecksWaitsForRunningChecks(t *testing.T) {
	t.Parallel()

	_, app, _ := mergeSite(t)
	app.App = ghapp.New(99, testAppKey(t), "http://unused.invalid")
	app.CheckDelay = time.Millisecond
	app.NoStartupChecks = true
	started := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})
	app.LockChecks(func(ctx context.Context, repo string, pr int) (func(), bool, error) {
		close(started)
		<-release // the check keeps running until the test lets it end
		close(finished)
		return nil, false, nil
	})

	ctx, cancel := context.WithCancel(context.Background())
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		app.StartChecks(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-release:
		default:
			close(release)
		}
		<-returned
		app.waitBackground()
	})

	app.queueCheck("acme/app", 42)
	<-started
	cancel()
	// Without the fix StartChecks returns at once; yielding gives it every
	// chance to (no sleeps).
	for range 20000 {
		select {
		case <-returned:
			t.Fatal("StartChecks returned while a check was still running")
		default:
		}
		runtime.Gosched()
	}
	close(release)
	<-returned
	select {
	case <-finished:
	default:
		t.Fatal("StartChecks returned before the check finished")
	}
}
