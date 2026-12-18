package web

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/listcache"
)

// permsFrom is a permission cache holding the entries, as the server keeps
// them.
func permsFrom(m map[string]permEntry) *listcache.LRU[string, permEntry] {
	c := listcache.NewLRU[string, permEntry](permsMax, permsMax, permOwner)
	for k, e := range m {
		c.Put(k, e)
	}
	return c
}

// With the permission answers full of one organization's accounts, another
// organization's answer kept a moment ago is not asked of the code host
// again (#3508).
func TestPermsEvictPerOrganization(t *testing.T) {
	t.Parallel()
	_, app := connectorApp(t, "write")
	_, lookups := permSwitch(t, app, "write")
	now := app.Now()
	app.permMu.Lock()
	app.perms = listcache.NewLRU[string, permEntry](3, 3, permOwner)
	app.permsCache().Put(permKey("octo", 1, "acme/app", false), permEntry{perm: "write", at: now, repo: "acme/app"})
	for _, id := range []int64{2, 3, 4, 5} {
		app.permsCache().Put(permKey("big", id, "Big/One", false), permEntry{perm: "write", at: now, repo: "Big/One"})
	}
	app.permsCache().Put(refusedKey("big", 2), permEntry{refused: []time.Time{now}})
	app.permMu.Unlock()

	got, err := app.permission(context.Background(), "octo", 1, "acme/app", false)
	if err != nil || got != "write" {
		t.Fatalf("permission: %q %v, want write", got, err)
	}
	if n := lookups(); n != 0 {
		t.Fatalf("the code host was asked %d times, want none: another organization's answers pushed it out", n)
	}
	if n := app.perms.Len(); n != 3 {
		t.Fatalf("%d answers kept, want 3", n)
	}
}

func TestPermOwner(t *testing.T) {
	t.Parallel()
	for key, want := range map[string]string{
		permKey("Octo", 1, "Acme/App", false):            "acme",
		permKey("octo", 0, "acme/app", true):             "acme",
		flightKey(permKey("octo", 1, "acme/app", false)): "acme",
		"token|" + permKey("octo", 1, "acme/app", false): "acme",
		orgRoleKey("Acme", "octo", 1):                    "acme",
		ownerAdminKey(1, "octo", 5, "Acme"):              "acme",
		refusedKey("octo", 1):                            "",
	} {
		if got := permOwner(key); got != want {
			t.Errorf("permOwner(%q) = %q, want %q", key, got, want)
		}
	}
}

// A page view noted a moment ago is not noted again, even after another
// organization's views fill the marks (#3508).
func TestViewMarksEvictPerOrganization(t *testing.T) {
	t.Parallel()
	s := &Server{}
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	s.views.last = listcache.NewLRU[string, time.Time](3, 3, viewOwner)
	if !s.viewDue("1|acme/app", now) {
		t.Fatal("a first view was not due")
	}
	for _, repo := range []string{"big/a", "big/b", "big/c", "big/d"} {
		s.viewDue("2|"+repo, now)
	}
	if s.viewDue("1|acme/app", now.Add(time.Second)) {
		t.Fatal("another organization's view was noted again after the marks filled")
	}
	if !s.viewDue("1|acme/app", now.Add(viewEvery)) {
		t.Fatal("a view older than viewEvery was not due")
	}
	if n := s.views.last.Len(); n != 3 {
		t.Fatalf("%d marks kept, want 3", n)
	}
}
