package web

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/dispatch"
	"github.com/mergepace/mergepace/internal/lease"
	"github.com/mergepace/mergepace/internal/mcp"
	"github.com/mergepace/mergepace/internal/oauth"
)

func TestConsentCannotBeForged(t *testing.T) {
	t.Parallel()

	site := connectorSite(t)
	u := site.URL
	evil := "https://evil.example/cb"
	resp, _ := http.Post(u+"/oauth/register", "application/json", strings.NewReader(`{"redirect_uris":["`+evil+`"]}`))
	var reg map[string]any
	json.NewDecoder(resp.Body).Decode(&reg)
	resp.Body.Close()
	clientID := reg["client_id"].(string)
	sum := sha256.Sum256([]byte(strings.Repeat("v", 50)))
	q := url.Values{"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {evil}, "state": {"s"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}, "decision": {"allow"}}
	browser, _ := signIn(t, site, "good")

	// The consent page carries only known fields: no hidden "decision".
	_, body := get(t, browser, u+"/oauth/authorize?"+q.Encode())
	if strings.Count(body, `name="decision"`) != 2 { // only the Allow and Cancel buttons
		t.Fatal("a decision from the URL was copied into the form")
	}
	// Clicking Cancel with a smuggled allow in front never issues a code.
	form := url.Values{}
	for k, v := range q {
		form[k] = v
	}
	form["decision"] = []string{"allow", "deny"}
	req, _ := http.NewRequest(http.MethodPost, u+"/oauth/authorize", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", u)
	r, _ := browser.Do(req)
	if loc := r.Header.Get("Location"); strings.Contains(loc, "code=") {
		t.Fatalf("two decisions issued a code: %s", loc)
	}

	// Bad requests are shown on the page, never redirected (no open redirect).
	bad := url.Values{"response_type": {"token"}, "client_id": {clientID}, "redirect_uri": {evil}}
	anon := noFollow()
	r, _ = anon.Get(u + "/oauth/authorize?" + bad.Encode())
	if r.StatusCode != http.StatusBadRequest || r.Header.Get("Location") != "" {
		t.Fatalf("bad request: %d %s", r.StatusCode, r.Header.Get("Location"))
	}
}

// TestConnectorClaimsBelongToTheirLogin: on the connector, a person renews
// or releases only their own sessions' claims, unless they administer the
// repository; anything else looks missing (#87).
func TestConnectorClaimsBelongToTheirLogin(t *testing.T) {
	t.Parallel()

	octo := context.WithValue(context.Background(), mcpUserKey{}, &oauth.User{Login: "octo", ID: 1})
	op := func(app *Server, id string, release bool) (any, error) {
		return app.mcpLeaseOp(octo, json.RawMessage(`{"lease_id":"`+id+`"}`), release)
	}
	const missing = "No active claim with that ID"

	_, app := connectorApp(t, "write")
	theirs, _ := app.Router.Leases.Grant("acme/app", "rival/b1", "#6", nil, time.Hour, time.Now())
	noOwner, _ := app.Router.Leases.Grant("acme/app", "b1", "#7", nil, time.Hour, time.Now())
	for _, id := range []string{theirs.ID, noOwner.ID} {
		for _, release := range []bool{false, true} {
			if _, err := op(app, id, release); err == nil || !strings.Contains(err.Error(), missing) {
				t.Fatalf("someone else's claim (release %v): %v, want %q", release, err, missing)
			}
		}
	}
	if l, ok := app.Router.Leases.Get(theirs.ID, time.Now()); !ok || !l.Expires.Equal(theirs.Expires) {
		t.Fatal("someone else's claim was changed")
	}

	// The same login, in any letter case, can.
	mine, _ := app.Router.Leases.Grant("acme/app", "OCTO/b1", "#8", nil, time.Minute, time.Now())
	if out, err := op(app, mine.ID, false); err != nil || !out.(lease.Lease).Expires.After(mine.Expires) {
		t.Fatalf("renew own claim: %v %v", out, err)
	}
	if _, err := op(app, mine.ID, true); err != nil {
		t.Fatalf("release own claim: %v", err)
	}
	if _, ok := app.Router.Leases.Get(mine.ID, time.Now()); ok {
		t.Fatal("own claim not released")
	}

	// A repository admin can release anyone's claim.
	_, admin := connectorApp(t, "admin")
	theirs, _ = admin.Router.Leases.Grant("acme/app", "rival/b1", "#6", nil, time.Hour, time.Now())
	if _, err := op(admin, theirs.ID, true); err != nil {
		t.Fatalf("admin release: %v", err)
	}
	if _, ok := admin.Router.Leases.Get(theirs.ID, time.Now()); ok {
		t.Fatal("admin release left the claim")
	}
	// And renew it.
	theirs, _ = admin.Router.Leases.Grant("acme/app", "rival/b1", "#6", nil, time.Minute, time.Now())
	if out, err := op(admin, theirs.ID, false); err != nil || !out.(lease.Lease).Expires.After(theirs.Expires) {
		t.Fatalf("admin renew: %v %v", out, err)
	}

	// Read access alone can't touch even one's own claim.
	_, reader := connectorApp(t, "read")
	own, _ := reader.Router.Leases.Grant("acme/app", "octo/b1", "#8", nil, time.Minute, time.Now())
	for _, release := range []bool{false, true} {
		if _, err := op(reader, own.ID, release); err == nil || !strings.Contains(err.Error(), missing) {
			t.Fatalf("read access (release %v): %v, want %q", release, err, missing)
		}
	}
}

// TestConnectorStatusHasNoClaimIDs: repo_status needs only read access, so
// it must not hand out the IDs that renew or release claims.
func TestConnectorStatusHasNoClaimIDs(t *testing.T) {
	t.Parallel()

	_, app := connectorApp(t, "read")
	l, _ := app.Router.Leases.Grant("acme/app", "rival/b1", "#6", []string{"a.go"}, time.Hour, time.Now())
	ctx := context.WithValue(context.Background(), mcpUserKey{}, &oauth.User{Login: "octo", ID: 1})
	var status *mcp.Tool
	tools := app.mcpTools(httptest.NewRequest("POST", "/mcp", nil))
	for i := range tools {
		if tools[i].Name == "repo_status" {
			status = &tools[i]
		}
	}
	if status == nil {
		t.Fatal("no repo_status tool")
	}
	out, err := status.Call(ctx, json.RawMessage(`{"repo":"acme/app"}`))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(out)
	if strings.Contains(string(b), l.ID) || strings.Contains(string(b), `"id"`) {
		t.Fatalf("repo_status shows a claim ID: %s", b)
	}
	var got struct {
		Leases []map[string]any `json:"leases"`
	}
	json.Unmarshal(b, &got)
	if len(got.Leases) != 1 || got.Leases[0]["agent"] != "rival/b1" || got.Leases[0]["task"] != "#6" {
		t.Fatalf("repo_status claims: %s", b)
	}
	if strings.Contains(string(b), `"held"`) {
		t.Fatalf("held shown without a dispatcher: %s", b)
	}
	// With the dispatcher on, it says why work was held back.
	app.Launch.Held = func(repo string) []dispatch.HeldReason {
		if repo != "acme/app" {
			t.Errorf("held asked for %q", repo)
		}
		return []dispatch.HeldReason{{Why: "Today's 24 starts are used up.", Since: time.Now(), Code: dispatch.HoldBudget}}
	}
	out, err = status.Call(ctx, json.RawMessage(`{"repo":"acme/app"}`))
	if err != nil {
		t.Fatal(err)
	}
	b, _ = json.Marshal(out)
	if !strings.Contains(string(b), `"held":["Today's 24 starts are used up."]`) {
		t.Fatalf("repo_status held: %s", b)
	}
	// No reviewer can be started (every reviewer launcher held or paused,
	// #3145): held says why, in the dispatcher's words.
	noReviewer := "No reviewer can be started for acme/app: Reviewer is " + dispatch.NoKeyWhy + "; Reviewer (strong) is paused."
	app.Launch.Held = func(string) []dispatch.HeldReason {
		return []dispatch.HeldReason{{Why: noReviewer, Since: time.Now(), Code: dispatch.HoldNoLauncher, Role: dispatch.RoleReviewer}}
	}
	out, err = status.Call(ctx, json.RawMessage(`{"repo":"acme/app"}`))
	if err != nil {
		t.Fatal(err)
	}
	var st struct {
		Held []string `json:"held"`
	}
	b, _ = json.Marshal(out)
	json.Unmarshal(b, &st)
	if !slices.Contains(st.Held, noReviewer) {
		t.Fatalf("repo_status held doesn't say why no reviewer starts: %s", b)
	}
}
