package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/web"
)

// The wired server keeps the heads Mergepace added to the merge queue in
// the database, with the merge holds (#4839); before the database is up
// every call fails, so the server keeps its memory mark only.
func TestMergeQueuedWiredToTheDatabase(t *testing.T) {
	t.Parallel()

	app, _ := web.New(&github.Client{}, config.Default(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	useDatabase(app, &persister{log: slog.New(slog.NewTextHandler(io.Discard, nil)), now: time.Now})
	mq, ok := app.MergeHolds.(web.MergeQueuedStore)
	if !ok {
		t.Fatal("MergeHolds doesn't keep queued heads")
	}
	ctx := context.Background()
	if err := mq.SaveMergeQueued(ctx, "acme/app", 1, "abc", time.Now()); !errors.Is(err, errNoDB) {
		t.Fatalf("save before the database is up: %v, want errNoDB", err)
	}
	if _, _, _, err := mq.MergeQueued(ctx, "acme/app", 1); !errors.Is(err, errNoDB) {
		t.Fatalf("read before the database is up: %v, want errNoDB", err)
	}
	if err := mq.DropMergeQueued(ctx, "acme/app", []int{1}); !errors.Is(err, errNoDB) {
		t.Fatalf("drop before the database is up: %v, want errNoDB", err)
	}
}

// Once saved, a merge's audit entry, a close or a push of another head
// drops the pull request's saved queued head; pr_merged alone (its audit
// entry still to read it) and a push of the same head keep it (#4839).
func TestDoneMergeQueuedForgotten(t *testing.T) {
	url := freshDB(t)
	ctx := context.Background()
	p, _, app := newPersister(t, url)
	p.load(ctx)
	at := time.Date(2026, 11, 27, 4, 0, 0, 0, time.UTC)
	const head = "abc123456789abc123456789abc123456789abcd"
	for pr := 1; pr <= 5; pr++ {
		if err := p.db.SaveMergeQueued(ctx, "acme/app", pr, head, at); err != nil {
			t.Fatal(err)
		}
	}
	app.Events.Add(events.Event{Repo: "acme/app", Kind: events.MergeRecorded, PR: 1})
	app.Events.Add(events.Event{Repo: "Acme/App", Kind: events.PRClosed, PR: 2})
	app.Events.Add(events.Event{Repo: "acme/app", Kind: events.PRPushed, PR: 3, Detail: "999999999999"})
	app.Events.Add(events.Event{Repo: "acme/app", Kind: events.PRPushed, PR: 4, Detail: head[:12]})
	app.Events.Add(events.Event{Repo: "acme/app", Kind: events.PRMerged, PR: 5})
	p.save(ctx)
	for pr, want := range map[int]bool{1: false, 2: false, 3: false, 4: true, 5: true} {
		if _, _, ok, err := p.db.MergeQueued(ctx, "acme/app", pr); err != nil || ok != want {
			t.Errorf("#%d saved %v %v, want %v", pr, ok, err, want)
		}
	}
}
