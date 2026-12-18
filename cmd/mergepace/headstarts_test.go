package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/route"
	"github.com/mergepace/mergepace/internal/web"
)

// #1376: the server's router reads reviewer starts from the database
// (route.Router.HeadStarts), so a reviewer started for a head but not yet
// called in isn't counted as unreviewed. Before the database is connected
// the read fails (the router then counts nothing as unreviewed).
func TestRouterReadsHeadStarts(t *testing.T) {
	r := &route.Router{}
	routerStarts(r, &persister{})
	if r.HeadStarts == nil {
		t.Fatal("the router can't read starts")
	}
	if _, err := r.HeadStarts(context.Background(), "acme/app", []string{"h1"}); !errors.Is(err, web.ErrNoDatabase) {
		t.Fatalf("before the database is up: %v, want web.ErrNoDatabase", err)
	}
	routerStarts(nil, &persister{}) // no router: nothing to wire
}

// The same with a database: a reviewer start for the head is read back.
func TestRouterReadsHeadStartsFromTheDatabase(t *testing.T) {
	p, leases, app := newPersister(t, freshDB(t))
	app.Router = &route.Router{Src: &github.Client{}, Leases: leases, Config: config.Default(), Now: time.Now}
	useDatabase(app, p)
	routerStarts(app.Router, p)
	p.conn.Store(p.db)
	st := launcher.Start{ID: "s-00000000b1", Repo: "acme/app", LauncherID: "l-aaaaaaaaaaaa", Role: launcher.RoleReviewer,
		Rule: "review", PR: 7, Head: "h7", Reason: "Mergepace started you.", At: time.Now().Add(-time.Minute), Result: launcher.ResultSent}
	if err := (launcherDB{p}).AddStart(context.Background(), st); err != nil {
		t.Fatal(err)
	}
	got, err := app.Router.HeadStarts(context.Background(), "acme/app", []string{"h7"})
	if err != nil || len(got) != 1 || got[0].ID != st.ID {
		t.Fatalf("starts for h7: %+v %v, want %s", got, err, st.ID)
	}
}
