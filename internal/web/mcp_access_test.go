package web

import (
	"context"
	"net/http"
	"testing"

	"github.com/mergepace/mergepace/internal/access"
	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
	"github.com/mergepace/mergepace/internal/ghapp"
)

// The access check's code host source at an organization level and its
// projects: an owner of the organization on the code host (by account ID)
// is Owner there; a member, someone else, a key of another code host or
// an organization the App isn't installed on is no role; a read that
// fails is no answer (refused), never a role.
func TestCodeHostRolesAtAnOrganization(t *testing.T) {
	t.Parallel()
	app, answer, _, _ := ownerAdminSite(t)
	// The App is installed on acme/app and acme/other.
	app.App = ghapp.New(1, testAppKey(t), githubtest.AppHost(t, "").URL)
	answer("octo", acmeAdmin, http.StatusOK)
	answer("mia", `{"state":"active","role":"member","user":{"login":"mia","id":2},"organization":{"login":"acme","id":50}}`, http.StatusOK)
	answer("bea", `{"message":"oops"}`, http.StatusInternalServerError)
	ctx := context.Background()
	check := app.accessCheck()
	host := app.GitHub.Host()
	org := access.Org(host+":50", "acme")
	project := access.ProjectIn("p-1", "Mobile app", org)
	octo := access.Who{Login: "octo", AccountID: 1, Via: access.ViaWeb}
	mia := access.Who{Login: "mia", AccountID: 2, Via: access.ViaWeb}

	for _, level := range []access.Level{org, project} {
		for _, fresh := range []bool{true, false} {
			if r, err := check.Role(ctx, octo, level, fresh); r != access.Owner || err != nil {
				t.Errorf("%v, owner, fresh %v: %v, %v; want owner", level.Kind, fresh, r, err)
			}
		}
		if ok, why := check.Can(ctx, octo, access.WidenConnection, level); !ok {
			t.Errorf("%v: the organization's owner can't widen a connection: %+v", level.Kind, why)
		}
		if r, err := check.Role(ctx, mia, level, true); r != access.None || err != nil {
			t.Errorf("%v, member: %v, %v; want no role", level.Kind, r, err)
		}
		if ok, why := check.Can(ctx, mia, access.Connect, level); ok || why.Reason != access.NoRole {
			t.Errorf("%v, member connects: ok %v, why %+v; want refused", level.Kind, ok, why)
		}
	}

	// octo's login, but another account: not the owner.
	if r, _ := check.Role(ctx, access.Who{Login: "octo", AccountID: 9}, org, true); r != access.None {
		t.Errorf("renamed login: %v, want no role", r)
	}
	// A person's own account is its owner, with no read.
	if r, err := check.Role(ctx, access.Who{Login: "solo", AccountID: 7}, access.Org(host+":7", "solo"), true); r != access.Owner || err != nil {
		t.Errorf("own account: %v, %v; want owner", r, err)
	}
	// Keys this code host didn't give, or that aren't keys, name no one.
	for _, id := range []string{"other.example:50", ":50", host + ":", host + ":x", host + ":-50", "50"} {
		if r, err := check.Role(ctx, octo, access.Org(id, "acme"), true); r != access.None || err != nil {
			t.Errorf("key %q: %v, %v; want no role", id, r, err)
		}
	}
	// No repository of the organization to ask through.
	if r, err := check.Role(ctx, octo, access.Org(host+":60", "zeta"), true); r != access.None || err != nil {
		t.Errorf("not installed: %v, %v; want no role", r, err)
	}
	// A read that fails is no answer: refused, not a role.
	bea := access.Who{Login: "bea", AccountID: 4, Via: access.ViaWeb}
	if ok, why := check.Can(ctx, bea, access.Connect, org); ok || why.Reason != access.NotAnswered {
		t.Errorf("failed read: ok %v, why %+v; want not answered", ok, why)
	}
	// Without the App, nobody is an organization's owner.
	app.App = nil
	if r, err := check.Role(ctx, octo, org, true); r != access.None || err != nil {
		t.Errorf("no App: %v, %v; want no role", r, err)
	}
}

// People's form of the same source: narrowed to one person at one
// organization, asked through the call's own repository (no App list
// needed); any other person, organization or level is no role.
func TestCodeHostRolesForOnePerson(t *testing.T) {
	t.Parallel()
	app, answer, _, _ := ownerAdminSite(t)
	answer("octo", acmeAdmin, http.StatusOK)
	answer("mia", `{"state":"active","role":"member","user":{"login":"mia","id":2},"organization":{"login":"acme","id":50}}`, http.StatusOK)
	ctx := context.Background()
	host := app.GitHub.Host()
	org := access.Org(host+":50", "acme")
	octo := access.Who{Login: "octo", AccountID: 1, Via: access.ViaWeb}
	mia := access.Who{Login: "mia", AccountID: 2, Via: access.ViaWeb}
	only := func(id int64) access.Checker {
		return access.Checker{Roles: codeHostRoles{s: app, only: &roleScope{accountID: id, orgID: org.ID, ownerID: 50, repo: "acme/app"}}}
	}

	if r, err := only(1).Role(ctx, octo, org, true); r != access.Owner || err != nil {
		t.Errorf("owner: %v, %v; want owner", r, err)
	}
	if r, err := only(1).Role(ctx, octo, access.ProjectIn("p-1", "Mobile app", org), true); r != access.Owner || err != nil {
		t.Errorf("owner at a project: %v, %v; want owner", r, err)
	}
	if r, err := only(2).Role(ctx, mia, org, true); r != access.None || err != nil {
		t.Errorf("member: %v, %v; want no role", r, err)
	}
	// Someone other than the call's person, even the owner: no role.
	if r, err := only(2).Role(ctx, octo, org, true); r != access.None || err != nil {
		t.Errorf("another person: %v, %v; want no role", r, err)
	}
	// Another organization, or a repository: no role.
	if r, err := only(1).Role(ctx, octo, access.Org(host+":60", "zeta"), true); r != access.None || err != nil {
		t.Errorf("another organization: %v, %v; want no role", r, err)
	}
	if r, err := only(1).Role(ctx, octo, access.Repo("acme/app"), true); r != access.None || err != nil {
		t.Errorf("a repository: %v, %v; want no role", r, err)
	}
	// A call that resolved no owner or no repository to ask through: no role.
	for _, sc := range []roleScope{{accountID: 1, orgID: org.ID, repo: "acme/app"}, {accountID: 1, orgID: org.ID, ownerID: 50}} {
		c := access.Checker{Roles: codeHostRoles{s: app, only: &sc}}
		if r, err := c.Role(ctx, octo, org, true); r != access.None || err != nil {
			t.Errorf("scope %+v: %v, %v; want no role", sc, r, err)
		}
	}
}
