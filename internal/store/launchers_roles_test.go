package store

import (
	"context"
	"slices"
	"testing"

	"github.com/mergepace/mergepace/internal/launcher"
)

// SetLauncherRoles changes only the roles, only while the launcher still
// serves from, and never adds a removed launcher again.
func TestSetLauncherRoles(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	l := testLauncher(t, "l-roles", "acme/app")
	l.Roles = []launcher.Role{launcher.RoleBuilder, launcher.RoleReviewer}
	l.RunsAs, l.RunsAsID = "octo", 1
	if err := db.SaveLauncher(ctx, l); err != nil {
		t.Fatal(err)
	}
	from := []launcher.Role{launcher.RoleBuilder, launcher.RoleReviewer}
	to := append(slices.Clone(from), launcher.RolePlanner)
	read := func() launcher.Launcher {
		t.Helper()
		ls, err := db.RepoLaunchers(ctx, "acme/app")
		if err != nil || len(ls) != 1 {
			t.Fatalf("read: %v %v", ls, err)
		}
		return ls[0]
	}

	if ok, err := db.SetLauncherPaused(ctx, "acme/app", l.ID, true); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, err := db.SetLauncherRoles(ctx, "ACME/app", l.ID, []launcher.Role{launcher.RoleBuilder}, to); ok || err != nil {
		t.Fatalf("changed roles it wasn't told the current ones of: %v %v", ok, err)
	}
	if ok, err := db.SetLauncherRoles(ctx, "ACME/app", l.ID, from, to); !ok || err != nil {
		t.Fatalf("SetLauncherRoles: %v %v", ok, err)
	}
	if got := read(); !got.Paused || !slices.Equal(got.Roles, to) || got.URL != l.URL || got.Role != l.Role {
		t.Fatalf("after: %+v", got)
	}
	if _, err := db.SetLauncherRoles(ctx, "acme/app", l.ID, to, []launcher.Role{"boss"}); err == nil {
		t.Fatal("took a role that doesn't exist")
	}
	if ok, _ := db.DeleteLauncher(ctx, "acme/app", l.ID); !ok {
		t.Fatal("not deleted")
	}
	if ok, err := db.SetLauncherRoles(ctx, "acme/app", l.ID, to, from); ok || err != nil {
		t.Fatalf("removed launcher: %v %v", ok, err)
	}
	if ls, _ := db.RepoLaunchers(ctx, "acme/app"); len(ls) != 0 {
		t.Fatalf("a removed launcher came back: %+v", ls)
	}
}
