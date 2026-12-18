package web

import (
	"context"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/duework"
	"github.com/mergepace/mergepace/internal/settings"
)

// #4916: in requests mode the read an event asks for after a read that is
// too recent is a wake of the cards' due-work job, and any copy may run it.
// Two servers share one scheduler store and one card store: the event lands
// on A, the job runs on B (which has no slot), and B reads once and saves
// the cards for every copy. A visit never waits on the job.
func TestLiveCardsEventReadRunsOnAnyCopy(t *testing.T) {
	t.Parallel()
	var offset atomic.Int64
	clock := func() time.Time { return tickNow.Add(time.Duration(offset.Load())) }
	shared := &MemoryLiveCards{}
	dueStore := newMemDueWork()
	var callsA, callsB atomic.Int64
	mk := func(holder string, calls *atomic.Int64) *Server {
		app, _ := savedCardsServer(t, shared, tickNow, calls)
		app.Now = clock
		app.Background = duework.Requests
		app.Settings = &settings.Store{Base: app.Config}
		if err := app.Settings.Set(settings.From("acme/app", app.Config)); err != nil {
			t.Fatal(err)
		}
		d, err := duework.New(dueStore, duework.Options{Holder: holder, Now: clock, Log: slog.New(slog.DiscardHandler)})
		if err != nil {
			t.Fatal(err)
		}
		if err := app.UseDueWork(d); err != nil {
			t.Fatal(err)
		}
		return app
	}
	a, b := mk("copy-a", &callsA), mk("copy-b", &callsB)

	b.registerLiveJob() // what a first visit on B does

	// A's first visit reads at once and saves.
	a.livePeek("acme/app")
	a.WaitLiveReads()
	readsA := a.live.Reads
	if readsA != 1 {
		t.Fatalf("the first visit made %d reads, want 1", readsA)
	}

	// Events right after that read: one wake, no read of their own.
	for range 5 {
		a.liveStale("acme/app")
	}
	a.WaitLiveReads()
	if a.live.Reads != readsA {
		t.Fatalf("events made %d reads before the job ran, want none", a.live.Reads-readsA)
	}
	if err := b.Due.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := a.Due.Wake(context.Background(), liveJobName, "acme/app"); err != nil {
		t.Fatal(err)
	}

	// Too soon: the job says when to come back and reads nothing.
	runB := func() int {
		t.Helper()
		rep, err := b.Due.RunDue(context.Background(), time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, r := range rep.Ran {
			if r.Job == liveJobName && r.Repo == "acme/app" {
				n++
			}
		}
		return n
	}
	runB()
	b.WaitLiveReads()
	if b.live.Reads != 0 {
		t.Fatalf("the job read inside liveCoalesce: %d", b.live.Reads)
	}

	// After liveCoalesce the other copy, with no slot, reads once from the
	// saved cards and saves the result.
	offset.Store(int64(liveCoalesce + time.Second))
	if err := a.Due.Wake(context.Background(), liveJobName, "acme/app"); err != nil {
		t.Fatal(err)
	}
	if runB() != 1 {
		t.Fatal("the job didn't run on the other copy")
	}
	b.WaitLiveReads()
	if b.live.Reads != 1 {
		t.Fatalf("the other copy made %d reads, want 1", b.live.Reads)
	}
	if a.live.Reads != readsA {
		t.Fatal("the copy that saw the event read again")
	}
	_, at, found, _ := shared.LiveCards(context.Background(), "acme/app")
	if !found || !at.Equal(clock()) {
		t.Fatalf("the job's read wasn't saved for every copy (found %v, at %v)", found, at)
	}

	// B ran the job, so A's flag is still set; once liveCoalesce has passed
	// a new event on A must wake the job again (or read), not stay silent.
	offset.Store(int64(2*liveCoalesce + 2*time.Second))
	a.liveStale("acme/app")
	a.WaitLiveReads()
	if a.live.Reads == readsA {
		if err := b.Due.Sync(context.Background()); err != nil {
			t.Fatal(err)
		}
		if runB() != 1 {
			t.Fatal("a new event on the copy that saw the first one woke nothing")
		}
	}
}

// #4916: a burst of visits to old cards makes one read, started inside the
// first visit on the viewer's token; the others answer from the saved cards.
func TestLiveCardsVisitBurstReadsOnce(t *testing.T) {
	t.Parallel()
	var calls atomic.Int64
	app, _ := savedCardsServer(t, &MemoryLiveCards{}, tickNow, &calls)
	app.Background = duework.Requests
	for range 5 {
		app.livePeek("acme/app")
	}
	app.WaitLiveReads()
	if app.live.Reads != 1 {
		t.Fatalf("five visits made %d reads, want 1", app.live.Reads)
	}
}

// #5055: in requests mode CPU is given only during a request, so an event's
// wake of the cards' job is made inside the call that handles the event: no
// goroutine is left running after liveStale returns, and the wake is saved.
func TestLiveCardsWakeIsMadeInsideTheEvent(t *testing.T) {
	t.Parallel()
	var calls atomic.Int64
	app, _ := savedCardsServer(t, &MemoryLiveCards{}, tickNow, &calls)
	app.Background = duework.Requests
	app.Settings = &settings.Store{Base: app.Config}
	if err := app.Settings.Set(settings.From("acme/app", app.Config)); err != nil {
		t.Fatal(err)
	}
	d, err := duework.New(newMemDueWork(), duework.Options{Holder: "copy-a", Now: app.Now, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	if err := app.UseDueWork(d); err != nil {
		t.Fatal(err)
	}
	app.livePeek("acme/app")
	app.WaitLiveReads() // the visit's read; the next event is inside liveCoalesce

	app.liveStale("acme/app")
	running := app.live.WG.Running()
	if running != 0 {
		t.Fatalf("%d goroutines still run after the event was handled, want none", running)
	}
	app.live.Mu.Lock()
	pending := app.live.M["acme/app"].Pending
	app.live.Mu.Unlock()
	if !pending {
		t.Fatal("the event didn't wake the job")
	}
}

// #5055: the read a job run makes stops when the run's context ends.
func TestLiveJobReadStopsWithTheRun(t *testing.T) {
	t.Parallel()
	var calls atomic.Int64
	app, _ := savedCardsServer(t, &MemoryLiveCards{}, tickNow, &calls)
	app.Background = duework.Requests
	app.live.Mu.Lock()
	app.live.SlotLocked("acme/app").Stale = true
	app.live.Mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := app.liveJobRun(ctx, "acme/app", tickNow); err != nil {
		t.Fatal(err)
	}
	app.WaitLiveReads()
	if n := calls.Load(); n != 0 {
		t.Fatalf("the read made %d calls after the run's context ended, want 0", n)
	}
	app.live.Mu.Lock()
	reads, stale := app.live.Reads, app.live.SlotLocked("acme/app").Stale
	app.live.Mu.Unlock()
	if reads != 0 || !stale {
		t.Fatalf("a run whose context ended started %d reads (stale %v), want none and still stale", reads, stale)
	}
}
