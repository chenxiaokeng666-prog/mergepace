package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/route"
)

// #5319: a server with a database keeps the approved text of tasks there.
// Until the database is connected every call fails (tasks stay held); then
// a hold saved by one server copy is read by another, as after a restart.
func TestServerKeepsTaskTexts(t *testing.T) {
	url := freshDB(t)
	p, leases, app := newPersister(t, url)
	app.Router = &route.Router{Src: &github.Client{}, Leases: leases, Config: config.Default(), Now: time.Now}
	useDatabase(app, p)
	texts := app.Router.TaskTexts
	if texts == nil {
		t.Fatal("no task texts store")
	}
	ctx := context.Background()
	at := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	if _, err := texts.TaskTexts(ctx, "acme/app", []string{"#1"}); !errors.Is(err, errNoDB) {
		t.Fatalf("read before the database is up: %v", err)
	}
	if err := texts.HoldTaskText(ctx, "acme/app", "#1", "mallory", at); !errors.Is(err, errNoDB) {
		t.Fatalf("hold before the database is up: %v", err)
	}
	p.conn.Store(p.db)
	if err := texts.ApproveTaskText(ctx, "acme/app", "#1", route.TextKey("Paths: a/**"), "octo", at, at); err != nil {
		t.Fatal(err)
	}
	if err := texts.HoldTaskText(ctx, "acme/app", "#1", "mallory", at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}

	// Another copy (or the same one restarted) reads the same hold.
	p2, leases2, app2 := newPersister(t, url)
	app2.Router = &route.Router{Src: &github.Client{}, Leases: leases2, Config: config.Default(), Now: time.Now}
	useDatabase(app2, p2)
	p2.conn.Store(p2.db)
	got, err := app2.Router.TaskTexts.TaskTexts(ctx, "acme/app", []string{"#1"})
	if err != nil {
		t.Fatal(err)
	}
	if r := got["#1"]; !r.Held || r.EditedBy != "mallory" || r.Approved != route.TextKey("Paths: a/**") {
		t.Fatalf("after a restart: %+v", got)
	}
}
