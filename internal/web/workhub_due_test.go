package web

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/duework"
	"github.com/mergepace/mergepace/internal/launcher"
)

// dueHub gives app a due-work scheduler on memory whose clock is c's.
func dueHub(t *testing.T, app *Server, c *clock) *duework.Scheduler {
	t.Helper()
	d, err := duework.New(newMemDueWork(), duework.Options{Holder: "test-copy", Now: c.now, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	if err := app.UseDueWork(d); err != nil {
		t.Fatal(err)
	}
	return d
}

// #4903: in requests mode the sweep is a due-work job: nothing sweeps a
// held work slot until the job is run, and the job runs the same sweep
// (a start nobody confirmed goes to the next waiting worker).
func TestSweepIsADueJobInRequestsMode(t *testing.T) {
	t.Parallel()

	app, srv, db := workHubServer(t)
	app.WaitLength = 20 * time.Second
	app.Background = duework.Requests
	c := newClock(time.Now()).set(app)
	d := dueHub(t, app, c)
	kind := app.WorkerKind().(workerKind) // starts no loop in requests mode
	tok1, k1 := worker(t, app, "reviewer")
	tok2, _ := worker(t, app, "reviewer")
	first := waitFor(srv.URL+"/api/v1/work/wait", tok1)
	waiting(app, 1)
	req := record(t, db, "s-0000d0e1", "reviewer", c.now())
	var o map[string]any
	out := startLeftPending(kind, launcher.Launcher{}, req, func() { o = (<-first)["start"].(map[string]any) })
	if out.Result != launcher.ResultPending {
		t.Fatalf("no ack yet: %+v", out)
	}
	if o["start_id"] != "s-0000d0e1" {
		t.Fatalf("first offer %v", o)
	}
	second := waitFor(srv.URL+"/api/v1/work/wait", tok2)
	waiting(app, 1)
	c.add(ackWithin + time.Second) // the answer is overdue, but no tick runs
	if st := db.start("s-0000d0e1"); st.Offer != launcher.OfferAnswered || st.Holder != k1.Nonce {
		t.Fatalf("swept without the job being run: %+v", st)
	}
	rep, err := d.RunDue(context.Background(), time.Minute)
	if err != nil || len(rep.Ran) != 1 || rep.Ran[0].Job != SweepJobName || rep.Ran[0].Err != nil {
		t.Fatalf("RunDue = %+v, %v", rep, err)
	}
	if o := (<-second)["start"].(map[string]any); o["start_id"] != "s-0000d0e1" {
		t.Fatalf("second offer %v", o)
	}
	// Not due again until its gap passes.
	if rep, _ := d.RunDue(context.Background(), time.Minute); len(rep.Ran) != 0 {
		t.Fatalf("ran again at once: %+v", rep)
	}
	c.add(sweepTick)
	if rep, _ := d.RunDue(context.Background(), time.Minute); len(rep.Ran) != 1 {
		t.Fatalf("not run after its gap: %+v", rep)
	}
	app.StopWaits()
}

// The scheduler may come before or after the worker kind: the job is
// registered once either way, and in always mode never.
func TestSweepJobRegistersOnce(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		mode        duework.Mode
		dueFirst    bool
		wantJobRuns int
	}{
		{"requests, kind first", duework.Requests, false, 1},
		{"requests, scheduler first", duework.Requests, true, 1},
		{"always", duework.Always, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			app, _, _ := workHubServer(t)
			app.Background = tc.mode
			c := newClock(time.Now()).set(app)
			var d *duework.Scheduler
			if tc.dueFirst {
				d = dueHub(t, app, c)
			}
			app.WorkerKind()
			if !tc.dueFirst {
				d = dueHub(t, app, c)
			}
			app.WorkerKind()
			if err := app.registerSweepJob(); err != nil {
				t.Fatalf("registered twice: %v", err)
			}
			rep, _ := d.RunDue(context.Background(), time.Minute)
			if len(rep.Ran) != tc.wantJobRuns {
				t.Fatalf("ran %d, want %d: %+v", len(rep.Ran), tc.wantJobRuns, rep)
			}
			app.StopWaits()
		})
	}
}
