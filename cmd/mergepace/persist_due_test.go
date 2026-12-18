package main

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/duework"
	"github.com/mergepace/mergepace/internal/events"
)

// #4906: in requests mode, with a clock that never moves and no timer
// running, a change made in one request is in the database when the
// request ends, and a second server copy on the same database reads it.
func TestRequestsModeWritesWhenChanged(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	url := freshDB(t)
	frozen := time.Now()
	p1, _, app1 := newPersister(t, url)
	p2, _, _ := newPersister(t, url)
	for _, p := range []*persister{p1, p2} {
		p.now = func() time.Time { return frozen }
	}
	app1.Background = duework.Requests
	p1.useRequests(app1)
	if !p1.requests {
		t.Fatal("requests mode wasn't turned on")
	}
	p1.load(ctx)
	p2.load(ctx)
	p1.isReady.Store(true)

	// An event recorded in a request is written before the request ends.
	app1.Events.Add(events.Event{Kind: events.PRMerged, Repo: "acme/app", PR: 7, At: frozen})
	if es := pending(app1.Events); len(es) != 0 {
		t.Fatalf("%d events still wait in memory, want none", len(es))
	}
	got, err := p2.db.RecentEvents(ctx, 10, 10, frozen)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].PR != 7 {
		t.Fatalf("the second copy reads %+v, want the merged pull request's event", got)
	}

	// A change of settings is written by the change itself (kick), and
	// what asks for another write (kickAgain) is written too.
	p1.kickAgain()
	app1.Events.Add(events.Event{Kind: events.PRClosed, Repo: "acme/app", PR: 8, At: frozen})
	p1.kick()
	if es := pending(app1.Events); len(es) != 0 {
		t.Fatalf("%d events wait after kick, want none", len(es))
	}
	select {
	case <-p1.kicks:
		t.Fatal("a kickAgain is still waiting after kick")
	default:
	}
}

// The first unsent save never waits on a timer either: kick before the
// saved state is read connects and reads it.
func TestRequestsModeKickBeforeReady(t *testing.T) {
	t.Parallel()
	url := freshDB(t)
	p1, _, app1 := newPersister(t, url)
	app1.Background = duework.Requests
	p1.useRequests(app1)
	p1.kicks = make(chan struct{}, 1)
	p1.kick()
	if !p1.loaded {
		t.Fatal("kick didn't read the saved state")
	}
}
