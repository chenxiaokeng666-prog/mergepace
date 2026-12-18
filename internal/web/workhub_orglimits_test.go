package web

// Waiting worker slots per organization (#1541; launch design, "Limits per
// organization on a shared server"): counted over the organization's
// repositories, each wait once, refused at the cap with 429 and
// Retry-After: 60, naming only the organization.

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/orglimits"
	"github.com/mergepace/mergepace/internal/store"
)

// waitOrgServer is a work hub server whose caps per organization are 10
// waiting slots, 30 for big and 1 for tiny.
func waitOrgServer(t *testing.T) (*Server, string) {
	t.Helper()
	app, srv, _ := workHubServer(t)
	l := orglimits.From(config.OrgLimits{WaitingSlots: new(10),
		Orgs: map[string]config.OrgCaps{"Big": {WaitingSlots: new(30)}, "tiny": {WaitingSlots: new(1)}}})
	app.limits().caps = &l
	return app, srv.URL
}

// workerFor makes a builder worker key for repos.
func workerFor(t *testing.T, app *Server, repos ...string) string {
	t.Helper()
	tok, c, err := app.Tokens.MakeWorker(repos, "builder", "", 0, app.Now())
	if err != nil {
		t.Fatal(err)
	}
	app.Issued.Add(c, app.Now())
	return tok
}

// fillWaits adds a wait of slots for repos to app's hub, as another
// worker's.
func fillWaits(app *Server, nonce string, slots int, repos ...string) {
	h := &app.hub
	h.mu.Lock()
	defer h.mu.Unlock()
	h.init()
	in := map[string]bool{}
	for _, r := range repos {
		in[r] = true
	}
	h.add(&waiter{key: agenttoken.Claims{Nonce: nonce}, repos: in, slots: slots, got: make(chan *offer, slots)})
}

// waitAnswer opens a wait and returns its status, Retry-After and error.
func waitAnswer(t *testing.T, url, tok string) (int, string, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	msg, _ := out["error"].(string)
	return resp.StatusCode, resp.Header.Get("Retry-After"), msg
}

func TestWaitingSlotsPerOrganization(t *testing.T) {
	t.Parallel()

	app, url := waitOrgServer(t)
	acme := workerFor(t, app, "acme/app")
	// 4 slots over two of acme's repositories count 4, not 8; 4 more: 8.
	fillWaits(app, "w1", 4, "acme/web", "acme/api")
	fillWaits(app, "w2", 4, "acme/web")
	app.hub.mu.Lock()
	n := app.hub.slotsPerOrg["acme"]
	app.hub.mu.Unlock()
	if n != 8 {
		t.Fatalf("acme counts %d slots, want 8", n)
	}
	// 3 more would make 11 of 10.
	code, retry, msg := waitAnswer(t, url+"/api/v1/work/wait?slots=3", acme)
	want := "acme's agents already have 10 worker slots waiting, the most at once. Ask for work every minute instead, or try again later."
	if code != http.StatusTooManyRequests || retry != "60" || msg != want {
		t.Fatalf("over the cap: %d %q %q", code, retry, msg)
	}
	// 2 more reach it: allowed.
	if code, _, msg := waitAnswer(t, url+"/api/v1/work/wait?slots=2", acme); code != http.StatusOK {
		t.Fatalf("at the cap: %d %q", code, msg)
	}
	// The wait ended: its slots no longer count.
	app.hub.mu.Lock()
	n = app.hub.slotsPerOrg["acme"]
	app.hub.mu.Unlock()
	if n != 8 {
		t.Fatalf("after the wait: acme counts %d slots, want 8", n)
	}

	// acme at its cap doesn't refuse another organization, nor name it.
	fillWaits(app, "w3", 2, "acme/app")
	other := workerFor(t, app, "other/app")
	if code, _, msg := waitAnswer(t, url+"/api/v1/work/wait?slots=8", other); code != http.StatusOK {
		t.Fatalf("another organization: %d %q", code, msg)
	}
	// A key for both is refused for the full one, naming only it.
	both := workerFor(t, app, "other/web", "acme/web")
	code, _, msg = waitAnswer(t, url+"/api/v1/work/wait", both)
	if code != http.StatusTooManyRequests || !strings.HasPrefix(msg, "acme's agents") || strings.Contains(msg, "other") {
		t.Fatalf("key for both: %d %q", code, msg)
	}

	// An override wins both ways: big may have 30, tiny 1.
	fillWaits(app, "b1", 8, "big/app")
	fillWaits(app, "b2", 8, "big/web")
	fillWaits(app, "b3", 8, "big/api")
	big := workerFor(t, app, "Big/App")
	if code, _, msg := waitAnswer(t, url+"/api/v1/work/wait?slots=6", big); code != http.StatusOK {
		t.Fatalf("raised override, at it: %d %q", code, msg)
	}
	code, _, msg = waitAnswer(t, url+"/api/v1/work/wait?slots=7", big)
	if code != http.StatusTooManyRequests || !strings.HasPrefix(msg, "Big's agents already have 30 worker slots") {
		t.Fatalf("raised override, over it: %d %q", code, msg)
	}
	tiny := workerFor(t, app, "tiny/app")
	if code, _, msg := waitAnswer(t, url+"/api/v1/work/wait?slots=2", tiny); code != http.StatusTooManyRequests || !strings.Contains(msg, " 1 worker slots") {
		t.Fatalf("lowered override: %d %q", code, msg)
	}
}

// orgFullCopies is fakeCopies whose JoinWait finds an organization over
// its cap of waiting slots, as the database says it.
type orgFullCopies struct {
	*fakeCopies
	org string
}

func (c orgFullCopies) JoinWait(ctx context.Context, w store.Wait, perRepo int, now time.Time) (bool, store.Full, error) {
	for _, r := range w.Repos {
		if orglimits.OrgOf(r) == c.org {
			return false, store.Full{Org: c.org}, nil
		}
	}
	return c.fakeCopies.JoinWait(ctx, w, perRepo, now)
}

// With several server copies, an organization over its cap counted in the
// database is refused the same way, naming it as its key writes it.
func TestWaitingSlotsPerOrganizationAcrossCopies(t *testing.T) {
	t.Parallel()

	app, url := waitOrgServer(t)
	app.ShareWaits(orgFullCopies{fakeCopies: &fakeCopies{servers: []*Server{app}}, org: "acme"}, false)
	t.Cleanup(app.StopWaits)
	tok := workerFor(t, app, "Acme/App")
	code, retry, msg := waitAnswer(t, url+"/api/v1/work/wait", tok)
	if code != http.StatusTooManyRequests || retry != "60" || !strings.HasPrefix(msg, "Acme's agents already have 10 worker slots waiting") {
		t.Fatalf("over the cap on the copies: %d %q %q", code, retry, msg)
	}
	if code, _, msg := waitAnswer(t, url+"/api/v1/work/wait", workerFor(t, app, "other/app")); code != http.StatusOK {
		t.Fatalf("another organization: %d %q", code, msg)
	}
}
