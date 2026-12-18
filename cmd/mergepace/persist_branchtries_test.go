package main

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/store"
)

// Once a pull request's merge or close is saved, Mergepace's saved tries
// to update its branch go; an open pull request's stay (#4706).
func TestClosedPullRequestsForgetBranchTries(t *testing.T) {
	url := freshDB(t)
	ctx := context.Background()
	p, _, app := newPersister(t, url)
	p.load(ctx)
	at := time.Date(2026, 11, 27, 4, 0, 0, 0, time.UTC)
	for _, pr := range []int{1, 2, 3} {
		if err := p.db.SaveBranchTry(ctx, "acme/app", store.BranchTry{PR: pr, Head: "h", Tries: 1, Done: true, GaveUp: true, First: at}, at); err != nil {
			t.Fatal(err)
		}
	}
	app.Events.Add(events.Event{Repo: "acme/app", Kind: events.PRMerged, PR: 1})
	app.Events.Add(events.Event{Repo: "Acme/App", Kind: events.PRClosed, PR: 2})
	app.Events.Add(events.Event{Repo: "acme/app", Kind: events.PRPushed, PR: 3, Detail: "abc123456789"})
	p.save(ctx)
	got, err := p.db.BranchTries(ctx, "acme/app")
	if err != nil || len(got) != 1 || got[0].PR != 3 {
		t.Fatalf("saved tries after pull requests 1 and 2 closed: %+v %v, want pull request 3's only", got, err)
	}
}
