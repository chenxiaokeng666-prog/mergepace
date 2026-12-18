package web

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mergepace/mergepace/internal/launcher"
)

// sweepCounter counts the sweeps (each one starts with ExpireAnswers).
type sweepCounter struct {
	*stateLaunchers
	sweeps atomic.Int32
}

func (f *sweepCounter) ExpireAnswers(ctx context.Context, before time.Time, why string, now time.Time) ([]launcher.Start, error) {
	f.sweeps.Add(1)
	return f.stateLaunchers.ExpireAnswers(ctx, before, why, now)
}

// #907: the sweep makes no call before the database is on, and runs once it
// is (at once for a server with DatabaseReady unset).
func TestSweepLoopWaitsForDatabase(t *testing.T) {
	t.Parallel()

	app, _, db := workHubServer(t)
	f := &sweepCounter{stateLaunchers: db}
	app.Launch.Store = f
	var ready atomic.Bool
	app.DatabaseReady = ready.Load

	// The loop runs in a bubble: its ticker is on fake time, so the ticks
	// pass when every goroutine is blocked, however slow the runner (#6670).
	synctest.Test(t, func(t *testing.T) {
		stop := make(chan struct{})
		done := make(chan struct{})
		go func() { app.sweepLoop(stop); close(done) }()

		time.Sleep(15 * sweepTick) // several ticks while the database is off
		synctest.Wait()
		if n := f.sweeps.Load(); n != 0 {
			t.Fatalf("%d sweeps before the database was on, want 0", n)
		}
		ready.Store(true)
		time.Sleep(sweepTick) // the next tick sweeps
		synctest.Wait()
		if n := f.sweeps.Load(); n != 1 {
			t.Fatalf("%d sweeps one tick after the database came on, want 1", n)
		}
		close(stop)
		<-done

		// DatabaseReady unset counts as ready: the loop sweeps at once.
		app.DatabaseReady = nil
		before := f.sweeps.Load()
		stop2, done2 := make(chan struct{}), make(chan struct{})
		go func() { app.sweepLoop(stop2); close(done2) }()
		synctest.Wait()
		if n := f.sweeps.Load(); n != before+1 {
			t.Fatalf("%d sweeps at the start of a loop with no DatabaseReady, want %d", n, before+1)
		}
		close(stop2)
		<-done2
	})
}
