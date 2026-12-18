package main

import (
	"context"
	"errors"
	"testing"

	"github.com/mergepace/mergepace/internal/events"
)

// One event the database refuses is found among the others, which are all
// written.
func TestSplitEventsFindsTheRefusedOne(t *testing.T) {
	t.Parallel()
	es := splitTestEvents(37)
	var saved []int
	refuse := func(part []events.Event) error {
		for _, e := range part {
			if e.PR == 20 {
				return errors.New("invalid byte")
			}
		}
		for _, e := range part {
			saved = append(saved, e.PR)
		}
		return nil
	}
	bad, done, ok := splitEvents(es, refuse)
	if !ok || done != 37 || len(bad) != 1 || bad[0].PR != 20 || len(saved) != 36 {
		t.Fatalf("bad=%v done=%d ok=%v saved=%d, want only #20 refused and 36 saved", bad, done, ok, len(saved))
	}
}

// A database that is away writes none, so none are dropped; a search that
// stops part-way settles only what it wrote, so none are written twice.
func TestSplitEventsStopsWithoutDroppingOrRepeating(t *testing.T) {
	t.Parallel()
	es := splitTestEvents(40)
	stop := func([]events.Event) error { return errSplitStop }
	if bad, done, ok := splitEvents(es, stop); ok || done != 0 || len(bad) != 0 {
		t.Errorf("a stopped search: bad=%v done=%d ok=%v, want none settled", bad, done, ok)
	}
	// The first half is saved, then the database goes away: every write
	// after it fails, down to single events.
	calls := 0
	away := func(part []events.Event) error {
		calls++
		if calls == 1 {
			return errors.New("refused") // the whole batch
		}
		if calls == 2 {
			return nil // the first half
		}
		return errors.New("connection lost")
	}
	bad, done, ok := splitEvents(es, away)
	if len(bad) != 0 || done != 20 || !ok {
		t.Errorf("database away mid-search: bad=%v done=%d ok=%v, want none dropped and 20 settled", bad, done, ok)
	}
	// Stopped after a success: only the saved prefix is settled.
	calls = 0
	limit := func(part []events.Event) error {
		calls++
		switch calls {
		case 1:
			return errors.New("refused")
		case 2:
			return nil
		}
		return errSplitStop
	}
	if bad, done, ok := splitEvents(es, limit); ok || done != 20 || len(bad) != 0 {
		t.Errorf("limit mid-search: bad=%v done=%d ok=%v, want 20 settled, none dropped", bad, done, ok)
	}
}

// A server stopped mid-burst loses no events: the last save writes them all,
// and a new copy reads them back.
func TestStopMidBurstLosesNoEvents(t *testing.T) {
	url := freshDB(t)
	ctx := context.Background()
	const burst = events.KeepPerRepo - 50 // a copy reads back at most KeepPerRepo per repository
	p1, _, app1 := newPersister(t, url)
	p1.load(ctx)
	for i := 1; i <= burst; i++ {
		app1.Events.Add(events.Event{Repo: "acme/app", Kind: events.PROpened, PR: i})
	}
	p1.save(ctx) // the shutdown save
	if n := len(pending(app1.Events)); n != 0 {
		t.Fatalf("%d events still unsaved after the last save", n)
	}
	if n := app1.Events.DroppedTotal(); n != 0 {
		t.Fatalf("%d events dropped, want 0", n)
	}
	p2, _, app2 := newPersister(t, url)
	p2.load(ctx)
	if r := app2.Events.Recent("acme/app", 1000); len(r) != burst {
		t.Fatalf("a new copy has %d of %d events", len(r), burst)
	}
}
