package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/store"
)

// #3163: a repository ID one server copy drops (as a webhook makes it) is
// forgotten by another copy on the same database at its next sync, and
// not by a copy for another code host.
func TestRepoIDDropsReachOtherCopies(t *testing.T) {
	t.Parallel()
	dbs := levelsDB(t, 3)
	ctx := context.Background()
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	ids := map[string]string{"acme/app": "1"}
	fetch := func(_ context.Context, owner, name string) (string, error) {
		if id, ok := ids[owner+"/"+name]; ok {
			return id, nil
		}
		return "", github.ErrNoRepo
	}
	copyOn := func(db *store.DB, host string) *github.RepoIDs {
		return &github.RepoIDs{Fetch: fetch, Now: clock, Shared: repoIDDropsDB{conn: func() *store.DB { return db }, host: host}}
	}
	a, b, other := copyOn(dbs[0], "github.com"), copyOn(dbs[1], "github.com"), copyOn(dbs[2], "ghe.example.com")
	for _, c := range []*github.RepoIDs{a, b, other} {
		if id, err := c.Current(ctx, "acme/app"); err != nil || id != "1" {
			t.Fatalf("Current = %q, %v; want 1", id, err)
		}
	}
	now = now.Add(10 * time.Minute)
	for _, c := range []*github.RepoIDs{b, other} {
		if err := c.SyncDrops(ctx); err != nil {
			t.Fatal(err)
		}
		if id, err := c.Cached("acme/app"); err != nil || id != "1" {
			t.Fatalf("before the drop: %q, %v; want 1 kept", id, err)
		}
	}

	// The repository is deleted and replaced under the same name; the
	// webhook reaches copy a.
	ids["acme/app"] = "2"
	if err := a.Drop(ctx, []string{"acme/app"}, []string{"1"}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Second)
	if err := b.SyncDrops(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Cached("acme/app"); !errors.Is(err, github.ErrIDUnknown) {
		t.Fatalf("copy b after the drop: %v, want ErrIDUnknown (old ID forgotten)", err)
	}
	if id, err := b.Current(ctx, "acme/app"); err != nil || id != "2" {
		t.Fatalf("copy b reads again: %q, %v; want 2", id, err)
	}
	if err := other.SyncDrops(ctx); err != nil {
		t.Fatal(err)
	}
	if id, err := other.Cached("acme/app"); err != nil || id != "1" {
		t.Fatalf("another code host's copy: %q, %v; want 1 kept", id, err)
	}
}

// Without a database connected, every call fails (fail closed).
func TestRepoIDDropsWithoutDatabase(t *testing.T) {
	t.Parallel()
	d := repoIDDropsDB{conn: func() *store.DB { return nil }, host: "github.com"}
	ctx := context.Background()
	if err := d.AddRepoIDDrops(ctx, []github.RepoIDDrop{{ID: "1"}}); !errors.Is(err, errNoDB) {
		t.Fatalf("AddRepoIDDrops: %v, want errNoDB", err)
	}
	if _, err := d.RepoIDDropsSince(ctx, time.Time{}, 0, 1); !errors.Is(err, errNoDB) {
		t.Fatalf("RepoIDDropsSince: %v, want errNoDB", err)
	}
	if err := d.DeleteRepoIDDropsBefore(ctx, time.Time{}); !errors.Is(err, errNoDB) {
		t.Fatalf("DeleteRepoIDDropsBefore: %v, want errNoDB", err)
	}
}
