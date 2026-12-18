package ghapp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// accessGitHub serves the app's and one installation's permissions.
type accessGitHub struct {
	installCalls, appCalls atomic.Int32
	tokenCalls             atomic.Int32
	appFails               atomic.Bool
	htmlURL                atomic.Value // string
	issues                 atomic.Value // the installation's "issues" level
}

func (g *accessGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/app":
		g.appCalls.Add(1)
		if g.appFails.Load() {
			http.Error(w, `{"message":"boom"}`, http.StatusBadGateway)
			return
		}
		fmt.Fprint(w, `{"slug":"mp","permissions":{"issues":"write","actions":"read","checks":"write"}}`)
	case "/repos/acme/app/installation":
		g.installCalls.Add(1)
		u, _ := g.htmlURL.Load().(string)
		lvl, _ := g.issues.Load().(string)
		fmt.Fprintf(w, `{"id":42,"html_url":%q,"permissions":{"issues":%q,"checks":"write"}}`, u, lvl)
	case "/app/installations/42/access_tokens":
		n := g.tokenCalls.Add(1)
		fmt.Fprintf(w, `{"token":"tok-%d","expires_at":"2026-11-08T13:00:00Z"}`, n)
	default:
		http.NotFound(w, r)
	}
}

func accessSetup(t *testing.T) (*App, *accessGitHub, *time.Time) {
	t.Helper()
	g := &accessGitHub{}
	g.htmlURL.Store("https://github.com/organizations/acme/settings/installations/42")
	g.issues.Store("read")
	srv := httptest.NewServer(g)
	t.Cleanup(srv.Close)
	now := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	a := New(7, testKey, srv.URL)
	a.Now = func() time.Time { return now }
	return a, g, &now
}

func TestAccessReadsPermissionsWithTheLookup(t *testing.T) {
	a, g, now := accessSetup(t)
	ctx := context.Background()
	acc, err := a.Access(ctx, "acme", "app")
	if err != nil {
		t.Fatal(err)
	}
	if acc.ID != 42 || acc.URL != "https://github.com/organizations/acme/settings/installations/42" {
		t.Fatalf("access = %+v", acc)
	}
	if acc.Allows("issues") || !acc.Allows("checks") || acc.Allows("actions") {
		t.Fatalf("allows: %+v", acc.Permissions)
	}
	// Installation and Access share one cached lookup.
	if _, err := a.Installation(ctx, "acme", "app"); err != nil {
		t.Fatal(err)
	}
	acc.Permissions["issues"] = "write" // a copy: the cache doesn't change
	if again, _ := a.Access(ctx, "acme", "app"); again.Allows("issues") || g.installCalls.Load() != 1 {
		t.Fatalf("calls = %d, again = %+v", g.installCalls.Load(), again)
	}
	// Accepted on GitHub: the installation event forgets the cache.
	g.issues.Store("write")
	a.Forget(42)
	if acc, _ := a.Access(ctx, "acme", "app"); !acc.Allows("issues") {
		t.Fatalf("after Forget: %+v", acc)
	}
	// And without an event, after ten minutes.
	g.issues.Store("read")
	*now = now.Add(installTTL)
	if acc, _ := a.Access(ctx, "acme", "app"); acc.Allows("issues") || g.installCalls.Load() != 3 {
		t.Fatalf("after the TTL: calls %d, %+v", g.installCalls.Load(), acc)
	}
}

func TestAccessLinksOnlyToHTTPS(t *testing.T) {
	for _, u := range []string{"javascript:alert(1)", "http://github.com/x", "https://user@github.com/x", "", "https://"} {
		a, g, _ := accessSetup(t)
		g.htmlURL.Store(u)
		acc, err := a.Access(context.Background(), "acme", "app")
		if err != nil || acc.URL != "" {
			t.Errorf("%q: url %q, err %v", u, acc.URL, err)
		}
	}
}

func TestAccessNotInstalled(t *testing.T) {
	a, _, _ := accessSetup(t)
	if _, err := a.Access(context.Background(), "acme", "other"); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("err = %v", err)
	}
}

func TestPermissionsAreReused(t *testing.T) {
	a, g, now := accessSetup(t)
	ctx := context.Background()
	p, err := a.Permissions(ctx)
	if err != nil || !Writes(p["issues"]) || Writes(p["actions"]) {
		t.Fatalf("permissions %v, err %v", p, err)
	}
	p["actions"] = "write"
	if p, _ := a.Permissions(ctx); Writes(p["actions"]) || g.appCalls.Load() != 1 {
		t.Fatalf("calls %d, %v", g.appCalls.Load(), p)
	}
	*now = now.Add(permsTTL)
	g.appFails.Store(true)
	if _, err := a.Permissions(ctx); err == nil {
		t.Fatal("a failed read gave no error")
	}
	// The failure is remembered for a minute, then tried again.
	g.appFails.Store(false)
	if _, err := a.Permissions(ctx); err == nil || g.appCalls.Load() != 2 {
		t.Fatalf("calls %d, err %v", g.appCalls.Load(), err)
	}
	*now = now.Add(slugFailTTL)
	if _, err := a.Permissions(ctx); err != nil || g.appCalls.Load() != 3 {
		t.Fatalf("calls %d, err %v", g.appCalls.Load(), err)
	}
}

func TestWrites(t *testing.T) {
	for lvl, want := range map[string]bool{"write": true, "admin": true, "read": false, "": false, "Write": false} {
		if Writes(lvl) != want {
			t.Errorf("Writes(%q) = %v", lvl, !want)
		}
	}
}

func TestRecheckReadsTheInstallationAgain(t *testing.T) {
	// The person accepted Issues: write on GitHub and came back before the
	// installation event: Recheck reads it fresh, and drops the token made
	// before (it keeps the old permissions).
	a, g, _ := accessSetup(t)
	ctx := context.Background()
	if acc, _ := a.Access(ctx, "acme", "app"); acc.Allows("issues") {
		t.Fatal("allowed before")
	}
	if tok, err := a.RepoToken(ctx, "acme", "app"); err != nil || tok != "tok-1" {
		t.Fatalf("token %q, %v", tok, err)
	}
	g.issues.Store("write")
	if acc, _ := a.Access(ctx, "acme", "app"); acc.Allows("issues") {
		t.Fatal("cached read changed by itself")
	}
	a.Recheck("ACME", "app")
	if acc, _ := a.Access(ctx, "acme", "app"); !acc.Allows("issues") || g.installCalls.Load() != 2 {
		t.Fatalf("after Recheck: %+v, %d lookups", acc, g.installCalls.Load())
	}
	if tok, err := a.RepoToken(ctx, "acme", "app"); err != nil || tok != "tok-2" {
		t.Fatalf("token after Recheck %q, %v", tok, err)
	}
	// Nothing cached: nothing to drop.
	a.Recheck("acme", "other")
}
