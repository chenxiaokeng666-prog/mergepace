package web

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/access"
	"github.com/mergepace/mergepace/internal/integration"
	"github.com/mergepace/mergepace/internal/integration/safehttp"
	"github.com/mergepace/mergepace/internal/store"
)

// fakeConnectionUses is fakeConnections that also keeps use: revokes,
// calls that worked and the read and write log (ConnectionUseStore).
type fakeConnectionUses struct {
	*fakeConnections
	log []store.ConnectionUse
}

func (f *fakeConnectionUses) SetConnectionSecretWhile(_ context.Context, id string, before, sealed []byte, set map[string]store.SecretSet, _ string, _ time.Time, inUse bool, revokedAt *time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	old, ok := f.rows[id]
	if !ok || !bytes.Equal(old.SealedSecret, before) || old.InUse() != inUse || (old.RevokedAt == nil) != (revokedAt == nil) {
		return false, nil
	}
	old.SealedSecret, old.SecretsSet = sealed, set
	f.rows[id] = old
	return true, nil
}

func (f *fakeConnectionUses) RevokeConnectionSecret(_ context.Context, id string, before []byte, by string, at time.Time) (store.Connection, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	old, ok := f.rows[id]
	if !ok || !bytes.Equal(old.SealedSecret, before) {
		return store.Connection{}, false, nil
	}
	old.SealedSecret, old.SecretsSet = nil, nil
	old.RevokedAt, old.RevokedBy, old.RevokedInUse = &at, by, old.InUse()
	f.rows[id] = old
	return old, true, nil
}

func (f *fakeConnectionUses) MarkConnectionUsed(_ context.Context, id, caller string, at time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	old, ok := f.rows[id]
	if !ok {
		return nil
	}
	if old.FirstUsed == nil {
		old.FirstUsed = &at
	}
	old.LastUsed, old.LastUsedBy = &at, caller
	f.rows[id] = old
	return nil
}

func (f *fakeConnectionUses) AddConnectionUse(_ context.Context, u store.ConnectionUse) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.log = append(f.log, u)
	return nil
}

func (f *fakeConnectionUses) lastUse(t *testing.T) store.ConnectionUse {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.log) == 0 {
		t.Fatal("nothing in the read and write log")
	}
	return f.log[len(f.log)-1]
}

type oneAddrResolver struct{ a netip.Addr }

func (r oneAddrResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return []netip.Addr{r.a}, nil
}

// trackerService is the tracker's service: a TLS server that counts what
// it is sent, and a shared client that reaches it as
// https://example.com:<port> (its certificate's name).
func trackerService(t *testing.T) (*integration.Client, string, *atomic.Int32) {
	t.Helper()
	var sent atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent.Add(1)
		w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	ap := netip.MustParseAddrPort(u.Host)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	c := &integration.Client{Name: "tracker", Title: "Tracker", HTTP: &safehttp.Client{
		TLS: &tls.Config{RootCAs: pool}, Resolver: oneAddrResolver{ap.Addr()},
		AllowAddr: func(a netip.Addr) bool { return a == ap.Addr() },
	}}
	return c, "https://example.com:" + u.Port(), &sent
}

// "May serve" is none or the repository itself, never while it is public,
// read fresh from the code host and refused when that can't be read.
func TestIntegrationsMayServe(t *testing.T) {
	t.Parallel()
	call, app, db, _, _, _ := integrationSite(t)
	var mu sync.Mutex
	public, publicErr, asked := false, error(nil), 0
	if code, body := call("PUT", "/tracker", `{"may_serve":["acme/app"]}`); code != http.StatusUnprocessableEntity || !strings.Contains(body, "can't check on this server whether acme/app is public") {
		t.Errorf("without the public check: %d %s", code, body)
	}
	app.RepoPublic = func(_ context.Context, repo string) (bool, error) {
		mu.Lock()
		defer mu.Unlock()
		asked++
		if repo != "acme/app" {
			t.Errorf("asked whether %s is public", repo)
		}
		return public, publicErr
	}
	for body, want := range map[string]string{
		`{"may_serve":["acme/web"]}`:              `can serve only acme/app. Send \"may_serve\" as [\"acme/app\"]`,
		`{"may_serve":["acme/app","acme/web"]}`:   "can serve only acme/app",
		`{"may_serve":["acme/app/x"]}`:            "can serve only acme/app",
		`{"may_serve":"acme/app"}`:                "Send a JSON object",
		`{"may_serve":["acme/app"],"audience":1}`: "Send a JSON object",
	} {
		if code, got := call("PUT", "/tracker", body); code < 400 || !strings.Contains(got, want) {
			t.Errorf("%s: %d %s", body, code, got)
		}
	}
	mu.Lock()
	public = true
	mu.Unlock()
	if code, body := call("PUT", "/tracker", `{"may_serve":["acme/app"]}`); code != http.StatusUnprocessableEntity || !strings.Contains(body, "acme/app is public, and a connection never serves a public repository") {
		t.Errorf("a public repository: %d %s", code, body)
	}
	mu.Lock()
	public, publicErr = false, errors.New("github down")
	mu.Unlock()
	if code, body := call("PUT", "/tracker", `{"may_serve":["acme/app"]}`); code != http.StatusServiceUnavailable || !strings.Contains(body, "Couldn't check with GitHub whether acme/app is public") {
		t.Errorf("the check failing: %d %s", code, body)
	}
	if len(db.rows) != 0 {
		t.Fatal("a refused call saved something")
	}
	mu.Lock()
	publicErr = nil
	mu.Unlock()
	if code, body := call("PUT", "/tracker", `{"may_serve":["ACME/App"]}`); code != http.StatusCreated || !strings.Contains(body, `"may_serve": [`+"\n"+`    "acme/app"`) {
		t.Fatalf("a private repository: %d %s", code, body)
	}
	if c := db.only(t); len(c.MayServe) != 1 || c.MayServe[0] != "acme/app" {
		t.Errorf("kept %v", c.MayServe)
	}
	// Left out, it is kept, without asking again; [] serves none.
	mu.Lock()
	before := asked
	mu.Unlock()
	if code, body := call("PUT", "/tracker", `{"options":{"team":"X"}}`); code != http.StatusOK || len(db.only(t).MayServe) != 1 {
		t.Errorf("left out: %d %s", code, body)
	}
	if code, body := call("PUT", "/tracker", `{"may_serve":[]}`); code != http.StatusOK || len(db.only(t).MayServe) != 0 {
		t.Errorf("none: %d %s", code, body)
	}
	mu.Lock()
	if asked != before {
		t.Errorf("asked again whether it is public for no repository")
	}
	mu.Unlock()
	var details []string
	for _, e := range integrationEvents(app) {
		details = append(details, e.Detail)
	}
	if got := strings.Join(details, "\n"); !strings.Contains(got, "Tracker: added; may serve acme/app") || !strings.Contains(got, "Tracker: options and scope changed; may serve no repository") {
		t.Errorf("events:\n%s", got)
	}
}

// A test of a connection is checked against its scope (nothing outside it
// is sent) and logged with who tested it, but doesn't put it in use. A
// call made for a repository it serves that works does; then "Revoke the
// secret" records that it was in use, and is shown with it.
func TestIntegrationsScopeUseAndRevoke(t *testing.T) {
	t.Parallel()
	call, app, plain, tracker, _, _ := integrationSite(t)
	db := &fakeConnectionUses{fakeConnections: plain}
	app.Connections = db
	app.RepoPublic = func(context.Context, string) (bool, error) { return false, nil }
	client, base, sent := trackerService(t)
	tracker.client, tracker.url, tracker.path = client, base, "/projects/WEB/issues?token=s3cr3t"

	if code, body := call("PUT", "/tracker", `{"options":{"team":"ABC"},"scope":{"projects":"WEB"},"may_serve":["acme/app"]}`); code != http.StatusCreated {
		t.Fatalf("add: %d %s", code, body)
	}
	if code, body := call("PUT", "/tracker/secret", `{"secrets":{"token":"tok-1"}}`); code != http.StatusOK {
		t.Fatalf("token: %d %s", code, body)
	}
	if code, body := call("POST", "/tracker/test", ``); code != http.StatusOK || !strings.Contains(body, `"ok": true`) || sent.Load() != 1 {
		t.Fatalf("test inside the scope: %d %s (%d sent)", code, body, sent.Load())
	}
	if u := db.lastUse(t); u.Outcome != integration.UseOK || u.By != "octo" || u.Caller != "page" || u.ReachKey != "projects" || u.ReachEntry != "WEB" ||
		u.Org != "acme" || u.Repo != "acme/app" || u.Integration != "tracker" || u.For != "" || u.Status != 200 || strings.Contains(u.Target, "/") {
		t.Errorf("logged %+v", u)
	}
	if c := db.only(t); c.InUse() {
		t.Error("a test put the connection in use")
	}

	tracker.mu.Lock()
	tracker.path = "/projects/FIN/issues?token=s3cr3t"
	tracker.mu.Unlock()
	code, body := call("POST", "/tracker/test", ``)
	if code != http.StatusOK || !strings.Contains(body, `"ok": false`) || !strings.Contains(body, "Tracker for acme/app can't reach FIN: it isn't in its projects. An admin of acme/app can widen it.") ||
		strings.Contains(body, "s3cr3t") || sent.Load() != 1 {
		t.Fatalf("test outside the scope: %d %s (%d sent)", code, body, sent.Load())
	}
	if u := db.lastUse(t); u.Outcome != integration.UseRefused || u.ReachEntry != "FIN" {
		t.Errorf("logged %+v", u)
	}

	// What a task source would do: a call for a repository it serves.
	conn := db.only(t)
	spec := tracker.Spec()
	ctx := integration.WithCaller(context.Background(), "task source")
	if _, err := client.Do(integration.WithGuard(ctx, app.connectionGuard("acme/app", spec, conn, "acme/web", "")), integration.Request{URL: base + "/projects/WEB"}); !errors.Is(err, integration.ErrOutOfScope) ||
		!strings.Contains(err.Error(), "may not serve acme/web") || sent.Load() != 1 {
		t.Errorf("for a repository it doesn't serve: %v", err)
	}
	if c := db.only(t); c.InUse() {
		t.Error("a refused call put the connection in use")
	}
	if _, err := client.Do(integration.WithGuard(ctx, app.connectionGuard("acme/app", spec, conn, "acme/app", "")), integration.Request{URL: base + "/projects/WEB"}); err != nil || sent.Load() != 2 {
		t.Fatalf("for its repository: %v", err)
	}
	if u := db.lastUse(t); u.Caller != "task source" || u.For != "acme/app" || u.Outcome != integration.UseOK {
		t.Errorf("logged %+v", u)
	}
	if code, body := call("GET", "", ``); code != http.StatusOK || !strings.Contains(body, `"in_use": true`) || !strings.Contains(body, `"last_used_by": "task source"`) {
		t.Fatalf("list after use: %d %s", code, body)
	}

	// Revoked while in use: recorded, shown, and the event says what stops.
	if code, body := call("DELETE", "/tracker/secret", ``); code != http.StatusOK || !strings.Contains(body, `"revoked_by": "octo"`) || !strings.Contains(body, `"revoked_at"`) ||
		strings.Contains(body, `"set": true`) {
		t.Fatalf("revoke: %d %s", code, body)
	}
	if c := db.only(t); c.SealedSecret != nil || !c.RevokedInUse || c.RevokedBy != "octo" {
		t.Errorf("after the revoke: %+v", c)
	}
	evs := integrationEvents(app)
	if last := evs[len(evs)-1]; last.Kind != eventIntegrationSecretRemoved || last.Detail != "Tracker: secrets revoked while in use: what used them stops" {
		t.Errorf("last event: %+v", last)
	}
	// An admin on the code host sets a new one.
	if code, body := call("PUT", "/tracker/secret", `{"secrets":{"token":"tok-2"}}`); code != http.StatusOK {
		t.Errorf("a new secret after the revoke: %d %s", code, body)
	}
}

// Changing a connection in use is refused to a role that only allows
// connecting, with who can and what to do now; Connect and RevokeSecret
// need admin.
func TestIntegrationMay(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		role   access.Role
		action access.Action
		code   int
		want   string
	}{
		{access.Admin, access.ChangeConnection, 0, ""},
		{access.Admin, access.Connect, 0, ""},
		{access.Owner, access.RevokeSecret, 0, ""},
		{access.Member, access.Connect, http.StatusForbidden, "Only the admins of acme/app can change its integrations."},
		{access.Member, access.RevokeSecret, http.StatusForbidden, "Only the admins of acme/app"},
		{access.Member, access.ChangeConnection, http.StatusForbidden, "Tracker is in use, so only someone with admin access to acme/app on GitHub can change it or remove it. Ask one of them, or revoke its secret to stop it now."},
		{access.None, access.ChangeConnection, http.StatusForbidden, "is in use"},
	} {
		w := httptest.NewRecorder()
		call := integrationCall{repo: "acme/app", role: c.role, spec: integration.Spec{Title: "Tracker"}}
		ok := call.may(w, c.action)
		if ok != (c.code == 0) || (c.code != 0 && (w.Code != c.code || !strings.Contains(w.Body.String(), c.want))) {
			t.Errorf("%v %v: %v %d %s", c.role, c.action, ok, w.Code, w.Body)
		}
	}
}
