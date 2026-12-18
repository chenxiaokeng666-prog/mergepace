package web

import (
	"context"
	"testing"

	"github.com/mergepace/mergepace/internal/access"
	"github.com/mergepace/mergepace/internal/oauth"
)

// The tests below cover #979: permission and need go through the one access
// check (internal/access), which fails closed.

// A permission GitHub gives that Mergepace doesn't know counts as none,
// for reads and writes alike.
func TestUnknownCodeHostPermissionIsNone(t *testing.T) {
	t.Parallel()
	_, app := connectorApp(t, "write")
	permSwitch(t, app, "superuser")
	if got, err := app.permission(context.Background(), "octo", 1, "acme/app", true); err != nil || got != "none" {
		t.Fatalf("permission = %q, %v; want none", got, err)
	}
	ctx := context.WithValue(context.Background(), mcpUserKey{}, &oauth.User{Login: "octo", ID: 1})
	for _, write := range []bool{false, true} {
		if err := app.need(ctx, "acme/app", write); err == nil {
			t.Errorf("need(write %v) allowed an unknown permission", write)
		}
	}
}

// A repository name the check doesn't know is no access, without asking
// GitHub.
func TestPermissionOfUnknownRepoAsksNobody(t *testing.T) {
	t.Parallel()
	_, app := connectorApp(t, "write")
	_, lookups := permSwitch(t, app, "admin")
	for _, repo := range []string{"", "acme", "acme/", "/app", "acme/app/x"} {
		if got, err := app.permission(context.Background(), "octo", 1, repo, true); err != nil || got != "none" {
			t.Errorf("permission(%q) = %q, %v; want none", repo, got, err)
		}
	}
	if n := lookups(); n != 0 {
		t.Errorf("%d lookups for unknown repositories, want 0", n)
	}
}

// The check asks GitHub again for an action that writes, and may use the
// kept answer only to show a page.
func TestAccessCheckFreshOnWrites(t *testing.T) {
	t.Parallel()
	_, app := connectorApp(t, "write")
	set, lookups := permSwitch(t, app, "admin")
	ctx := context.Background()
	who := access.Who{Login: "octo", AccountID: 1}
	repo := access.Repo("acme/app")
	if ok, why := app.accessCheck().Can(ctx, who, access.EditSettings, repo); !ok || lookups() != 1 {
		t.Fatalf("admin edit: ok %v (%+v), %d lookups", ok, why, lookups())
	}
	set("read") // access lowered on GitHub
	if ok, _ := app.accessCheck().Shown(ctx, who, access.EditSettings, repo); !ok || lookups() != 1 {
		t.Fatalf("page check: ok %v, %d lookups; want the kept admin answer", ok, lookups())
	}
	if ok, _ := app.accessCheck().Can(ctx, who, access.See, repo); !ok || lookups() != 1 {
		t.Fatalf("see: ok %v, %d lookups; want the kept answer", ok, lookups())
	}
	for _, a := range []access.Action{access.EditSettings, access.Work} {
		ok, why := app.accessCheck().Can(ctx, who, a, repo)
		if ok || why.Reason != access.NoRole || why.Role != access.Viewer {
			t.Errorf("%v after the change: ok %v, why %+v; want refused as a viewer", a, ok, why)
		}
	}
	set("outage")
	// The refusal just kept is reused for a minute (refusalTTL); past it,
	// an outage refuses rather than allowing from the older answer.
	app.permMu.Lock()
	app.perms = nil
	app.permMu.Unlock()
	ok, why := app.accessCheck().Can(ctx, who, access.Work, repo)
	if ok || why.Reason != access.NotAnswered || why.Err == nil {
		t.Errorf("work during an outage: ok %v, why %+v; want not answered", ok, why)
	}
}
