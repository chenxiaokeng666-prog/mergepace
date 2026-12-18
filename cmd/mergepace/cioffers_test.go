package main

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/store"
	"github.com/mergepace/mergepace/internal/web"
)

// #259, #1477: the server keeps "Add agents › CI" offers through launcherDB
// (a web.CIOfferStore). Before the database is connected every call fails,
// so no offer is saved and none is added.
func TestCIOffersNeedTheDatabase(t *testing.T) {
	l := launcherDB{&persister{}}
	ctx := context.Background()
	if err := l.SaveCIOffer(ctx, store.CIOffer{Repo: "acme/app"}); !errors.Is(err, web.ErrNoDatabase) {
		t.Fatalf("save before the database is up: %v, want web.ErrNoDatabase", err)
	}
	if _, ok, err := l.CIOfferOf(ctx, "acme/app"); ok || !errors.Is(err, web.ErrNoDatabase) {
		t.Fatalf("read before the database is up: ok %v, %v", ok, err)
	}
	if ok, err := l.TakeCIOffer(ctx, "acme/app", time.Now()); ok || !errors.Is(err, web.ErrNoDatabase) {
		t.Fatalf("take before the database is up: ok %v, %v", ok, err)
	}
	if ok, err := l.SetCIOfferFailed(ctx, "acme/app", time.Now(), "x"); ok || !errors.Is(err, web.ErrNoDatabase) {
		t.Fatalf("fail before the database is up: ok %v, %v", ok, err)
	}
}

// The same with a database: an offer saved through launcherDB is read back
// whole, marked failed, and taken once.
func TestCIOffersRoundTrip(t *testing.T) {
	p, _, _ := newPersister(t, freshDB(t))
	p.conn.Store(p.db)
	l := launcherDB{p}
	ctx := context.Background()
	o := store.CIOffer{Repo: "acme/app", RepoHost: "github.com", RepoID: "42", Login: "octo", AccountID: 7,
		Workflow: "mergepace-launcher.yml", FileSHA: "new", BaseSHA: "old", Roles: []string{"builder", "reviewer"},
		Tiers: []string{"strong"}, Created: time.Now().UTC()}
	if err := l.SaveCIOffer(ctx, o); err != nil {
		t.Fatal(err)
	}
	got, ok, err := l.CIOfferOf(ctx, "Acme/App")
	if err != nil || !ok {
		t.Fatalf("read back: ok %v, %v", ok, err)
	}
	if got.Repo != o.Repo || got.RepoHost != o.RepoHost || got.RepoID != o.RepoID || got.Login != o.Login || got.AccountID != o.AccountID ||
		got.Workflow != o.Workflow || got.FileSHA != o.FileSHA || got.BaseSHA != o.BaseSHA || !slices.Equal(got.Roles, o.Roles) ||
		!slices.Equal(got.Tiers, o.Tiers) || !got.Created.Equal(o.Created.Truncate(time.Microsecond)) || got.Failed != "" {
		t.Fatalf("read back %+v, saved %+v", got, o)
	}
	if ok, err := l.SetCIOfferFailed(ctx, "acme/app", got.Created, "changed"); err != nil || !ok {
		t.Fatalf("mark failed: ok %v, %v", ok, err)
	}
	if got, _, _ := l.CIOfferOf(ctx, "acme/app"); got.Failed != "changed" {
		t.Fatalf("failed = %q", got.Failed)
	}
	if ok, err := l.TakeCIOffer(ctx, "acme/app", got.Created); err != nil || !ok {
		t.Fatalf("take: ok %v, %v", ok, err)
	}
	if ok, _ := l.TakeCIOffer(ctx, "acme/app", got.Created); ok {
		t.Fatal("taken twice")
	}
}
