package main

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/store"
)

// levelDispatchDB is fakeDispatchDB with launchers at a level: owners has
// some, and LaunchersInForce needs the repository's IDs while above is set,
// as store.DB.LaunchersInForce does.
type levelDispatchDB struct {
	*fakeDispatchDB
	owners []string
	above  bool
	asked  []store.LauncherRepo
}

func (d *levelDispatchDB) LauncherOwners(context.Context) ([]string, error) { return d.owners, nil }

func (d *levelDispatchDB) LaunchersInForce(_ context.Context, r store.LauncherRepo) ([]launcher.Launcher, error) {
	d.asked = append(d.asked, r)
	if d.above && r.RepoID == "" {
		return nil, store.ErrLauncherLevelsUnknown
	}
	return []launcher.Launcher{{ID: "l-org000000001", Repo: "acme", Level: launcher.LevelOrg, LevelKey: "github.com:1"}}, nil
}

func (d *levelDispatchDB) SharedStarts(context.Context, []string, time.Time) ([]launcher.Start, error) {
	return nil, nil
}

func (d *levelDispatchDB) SetSharedBroken(context.Context, string, string) (bool, error) {
	return false, nil
}

func TestKicksReachRepositoriesOfOrganizationsWithLevelLaunchers(t *testing.T) {
	t.Parallel()
	app, _, log := dispatchApp(t, true)
	db := &levelDispatchDB{fakeDispatchDB: &fakeDispatchDB{repos: []string{"other/own"}}, owners: []string{"Acme"}}
	k := newDispatcher(app, db, log)
	k.load(context.Background())
	for repo, want := range map[string]bool{"acme/web": true, "ACME/new": true, "other/own": true, "other/web": false, "acme": false} {
		if got := k.has(repo); got != want {
			t.Errorf("has(%q) = %v, want %v", repo, got, want)
		}
	}
}

func TestCheckingStoreReadsIDsOnlyWhenLevelsNeedThem(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	reads := 0
	repoID := func(context.Context, string) (string, string) { reads++; return "github.com", "42" }

	// Nothing at a level: one read of the store, no code host read.
	db := &levelDispatchDB{fakeDispatchDB: &fakeDispatchDB{}}
	c := checkingStore{Store: db, repoID: repoID}
	if ls, err := c.LaunchersInForce(ctx, "acme/app"); err != nil || len(ls) != 1 {
		t.Fatalf("LaunchersInForce = %v, %v", ls, err)
	}
	if reads != 0 || len(db.asked) != 1 {
		t.Fatalf("%d ID reads and %d store reads, want 0 and 1", reads, len(db.asked))
	}

	// Something at a level: the IDs are read and sent.
	db = &levelDispatchDB{fakeDispatchDB: &fakeDispatchDB{}, above: true}
	c.Store = db
	if ls, err := c.LaunchersInForce(ctx, "acme/app"); err != nil || len(ls) != 1 {
		t.Fatalf("LaunchersInForce = %v, %v", ls, err)
	}
	if reads != 1 || len(db.asked) != 2 || db.asked[1] != (store.LauncherRepo{Name: "acme/app", Host: "github.com", RepoID: "42"}) {
		t.Fatalf("%d ID reads, asked %+v", reads, db.asked)
	}

	// Without a way to read the IDs it stays refused (fail closed).
	c.repoID = nil
	if _, err := c.LaunchersInForce(ctx, "acme/app"); err != store.ErrLauncherLevelsUnknown {
		t.Fatalf("err = %v, want ErrLauncherLevelsUnknown", err)
	}

	// A store without levels: the repository's own launchers.
	own := &fakeDispatchDB{launchers: []launcher.Launcher{{ID: "l-own000000001", Repo: "acme/app"}}}
	c = checkingStore{Store: own, repoID: repoID}
	if ls, err := c.LaunchersInForce(ctx, "acme/app"); err != nil || len(ls) != 1 || ls[0].ID != "l-own000000001" {
		t.Fatalf("LaunchersInForce = %v, %v", ls, err)
	}
}
