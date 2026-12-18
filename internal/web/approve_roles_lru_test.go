package web

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/listcache"
)

// countStarts counts the starts read from the database.
type countStarts struct {
	*startsDB
	n atomic.Int64
}

func (c *countStarts) Start(ctx context.Context, repo, id string) (launcher.Start, bool, error) {
	c.n.Add(1)
	return c.startsDB.Start(ctx, repo, id)
}

// With the start roles full of one organization's starts, another
// organization's start read a moment ago is not read again (#3508).
func TestStartRolesEvictPerOrganization(t *testing.T) {
	t.Parallel()
	_, app, _ := mergeSite(t)
	db := &countStarts{startsDB: newStartsDB(
		launcher.Start{ID: "s-00000000a1", Repo: "acme/app", Role: launcher.RoleBuilder},
		launcher.Start{ID: "s-00000000b1", Repo: "Big/one", Role: launcher.RoleBuilder},
		launcher.Start{ID: "s-00000000b2", Repo: "Big/one", Role: launcher.RoleBuilder},
		launcher.Start{ID: "s-00000000b3", Repo: "Big/one", Role: launcher.RoleBuilder},
		launcher.Start{ID: "s-00000000b4", Repo: "Big/one", Role: launcher.RoleBuilder},
	)}
	app.Launch.Store = db
	m := app.roleMemo()
	m.starts = listcache.NewLRU[string, startRole](3, 3, roleMemoOwner)
	ctx := context.Background()
	if _, err := app.startOf(ctx, "acme/app", "s-00000000a1"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"s-00000000b1", "s-00000000b2", "s-00000000b3", "s-00000000b4"} {
		if _, err := app.startOf(ctx, "Big/one", id); err != nil {
			t.Fatal(err)
		}
	}
	before := db.n.Load()
	got, err := app.startOf(ctx, "acme/app", "s-00000000a1")
	if err != nil || !got.found {
		t.Fatalf("start = %+v, %v", got, err)
	}
	if db.n.Load() != before {
		t.Fatal("another organization's start was read again after the cache filled")
	}
	if m.starts.Len() != 3 {
		t.Fatalf("len = %d, want 3", m.starts.Len())
	}
}

// The launcher sets evict per organization too.
func TestMultiRoleSetsEvictPerOrganization(t *testing.T) {
	t.Parallel()
	_, app, _ := mergeSite(t)
	db := newStartsDB()
	for _, r := range []string{"acme/app", "Big/a", "Big/b", "Big/c", "Big/d"} {
		db.saved["l-"+r] = launcher.Launcher{ID: "l-" + r, Repo: r, Kind: "webhook", Role: launcher.RoleBuilder, RunsAs: "octo", RunsAsID: 1}
	}
	app.Launch.Store = db
	m := app.roleMemo()
	m.multi = listcache.NewLRU[string, multiRoleSet](3, 3, roleMemoOwner)
	ctx := context.Background()
	for _, r := range []string{"acme/app", "Big/a", "Big/b", "Big/c", "Big/d"} {
		if _, err := app.launcherSet(ctx, r, "octo", 1); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := m.multi.Get("acme/app"); !ok {
		t.Fatal("another organization's launcher set was evicted")
	}
	if m.multi.Len() != 3 {
		t.Fatalf("len = %d, want 3", m.multi.Len())
	}
}
