package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/web"
)

// A shutdown writes the pending events to the store before its deadline,
// and logs nothing about unsaved changes.
func TestShutdownWritesPendingEvents(t *testing.T) {
	url := freshDB(t)
	ctx := context.Background()
	p1, _, app1 := newPersister(t, url)
	p1.load(ctx)
	var logged bytes.Buffer
	p1.log = slog.New(slog.NewTextHandler(&logged, nil))
	for i := 0; i < 5; i++ {
		app1.Events.Add(events.Event{Repo: "acme/app", Kind: events.ClaimGranted, Agent: "octo/b1", Task: "#5"})
	}
	if !p1.saveAtShutdown(ctx, p1.save) {
		t.Fatal("the save didn't finish")
	}
	if n := len(pending(app1.Events)); n != 0 {
		t.Fatalf("%d events still pending after the shutdown save", n)
	}
	if logged.Len() != 0 {
		t.Fatalf("logged for a clean shutdown: %s", logged.String())
	}
	p2, _, app2 := newPersister(t, url)
	p2.load(ctx)
	if r := app2.Events.Recent("acme/app", 10); len(r) != 5 {
		t.Fatalf("events after a restart: %d, want 5", len(r))
	}
}

// A store that never answers: the shutdown returns when its deadline ends,
// and says how many events weren't written (counts only).
func TestShutdownReturnsWhenStoreBlocks(t *testing.T) {
	t.Parallel()
	var logged bytes.Buffer
	app, _ := web.New(&github.Client{}, config.Default(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	p := &persister{app: app, log: slog.New(slog.NewTextHandler(&logged, nil)), now: time.Now}
	app.Events.Add(events.Event{Repo: "acme/app", Kind: events.ClaimGranted, Agent: "octo/b1", Task: "#5"})
	app.Events.Add(events.Event{Repo: "acme/app", Kind: events.ClaimGranted, Agent: "octo/b1", Task: "#6"})

	ctx, cancel := context.WithCancel(context.Background())
	release := make(chan struct{})
	started := make(chan struct{})
	defer close(release)
	go func() { // the deadline arrives while the store is stuck
		<-started
		cancel()
	}()
	finished := p.saveAtShutdown(ctx, func(context.Context) {
		close(started)
		<-release // ignores ctx, like a hung connection
	})
	if finished {
		t.Fatal("reported a finished save while the store was stuck")
	}
	out := logged.String()
	if !strings.Contains(out, "events=2") || !strings.Contains(out, "didn't answer in time") {
		t.Fatalf("log didn't say what wasn't written: %s", out)
	}
	if strings.Contains(out, "acme/app") || strings.Contains(out, "octo/b1") {
		t.Fatalf("log names a repository or agent: %s", out)
	}
}
