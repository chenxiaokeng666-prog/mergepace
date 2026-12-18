package web

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"html"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/auth"
	"github.com/mergepace/mergepace/internal/integration/secret"
)

// sessionsDB is a database of sessions that keeps none: reading one finds
// nothing, or fails while down.
type sessionsDB struct {
	auth.Backend
	down atomic.Bool
}

func (d *sessionsDB) LoadSignIn(context.Context, string, time.Time) (auth.SavedSession, bool, error) {
	if d.down.Load() {
		return auth.SavedSession{}, false, errors.New("database down")
	}
	return auth.SavedSession{}, false, nil
}

// #2133, #2140: Allow refused, through the server's own sign-in: no
// session says it ended; a session not saved to the database (made before
// sessions were kept there) is sent straight to GitHub sign-in, coming
// back to the same consent page; during an outage, to try again in a
// minute (signing in again would fail too). Deny always works.
func TestConnectorAllowRefused(t *testing.T) {
	t.Parallel()
	site, app := connectorApp(t, "write")
	u := site.URL
	cb := "https://claude.ai/api/mcp/auth_callback"
	resp, err := http.Post(u+"/oauth/register", "application/json", strings.NewReader(`{"redirect_uris":["`+cb+`"],"client_name":"Claude","token_endpoint_auth_method":"none"}`))
	if err != nil {
		t.Fatal(err)
	}
	var reg map[string]any
	json.NewDecoder(resp.Body).Decode(&reg)
	resp.Body.Close()
	clientID, _ := reg["client_id"].(string)
	if clientID == "" {
		t.Fatalf("register: %d %v", resp.StatusCode, reg)
	}
	sum := sha256.Sum256([]byte(strings.Repeat("v", 50)))
	q := url.Values{"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {cb}, "state": {"st8"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"},
		"scope": {"mergepace"}, "resource": {u + "/mcp"}}
	press := func(c *http.Client, decision string) (*http.Response, string) {
		t.Helper()
		form := url.Values{"decision": {decision}}
		for k, v := range q {
			form[k] = v
		}
		req, _ := http.NewRequest(http.MethodPost, u+"/oauth/authorize", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", u)
		r, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		return r, string(b)
	}

	anon := noFollow()
	if r, body := press(anon, "allow"); r.StatusCode != http.StatusUnauthorized || !strings.Contains(body, "Your session has ended. Start connecting again.") {
		t.Fatalf("no session: %d %s", r.StatusCode, body)
	}
	if r, _ := press(anon, "deny"); r.StatusCode != http.StatusFound || !strings.Contains(r.Header.Get("Location"), "error=access_denied") {
		t.Fatalf("Deny without a session: %d %s", r.StatusCode, r.Header.Get("Location"))
	}

	browser, _ := signIn(t, site, "good") // before sessions are kept in the database: unsaved
	sealer, err := secret.NewSealer(testKey)
	if err != nil {
		t.Fatal(err)
	}
	db := &sessionsDB{}
	app.Auth.UseDatabase(func() auth.Backend { return db }, sealer)
	if code, body := get(t, browser, u+"/oauth/authorize?"+q.Encode()); code != http.StatusOK || !strings.Contains(body, "octo") {
		t.Fatalf("consent page with an unsaved session: %d", code)
	}
	r, body := press(browser, "allow")
	i := strings.Index(body, `<a href="`)
	if r.StatusCode != http.StatusUnauthorized || !strings.Contains(body, ">Sign in again</a>") || i < 0 {
		t.Fatalf("unsaved session: %d %s", r.StatusCode, body)
	}
	link := html.UnescapeString(body[i+len(`<a href="`):])
	link = link[:strings.Index(link, `"`)]
	to, _ := url.Parse(link)
	back, _ := url.Parse(to.Query().Get("next"))
	if to.Path != "/login/github" || back == nil || back.Path != "/oauth/authorize" || back.Query().Get("client_id") != clientID {
		t.Fatalf("Sign in again goes to %q, want GitHub sign-in coming back to the consent page", link)
	}

	db.down.Store(true)
	if r, body := press(browser, "allow"); r.StatusCode != http.StatusServiceUnavailable || r.Header.Get("Retry-After") != "60" || !strings.Contains(body, "Try again in a minute") {
		t.Fatalf("unsaved session, database down: %d %v %s", r.StatusCode, r.Header, body)
	}
	if r, _ := press(browser, "deny"); r.StatusCode != http.StatusFound || !strings.Contains(r.Header.Get("Location"), "error=access_denied") {
		t.Fatalf("Deny, database down: %d %s", r.StatusCode, r.Header.Get("Location"))
	}
}

// #2375: through the connector, a reviewer run of a routine with every
// role gets its approval key in start_info's answer (not in its role text,
// which says how to use it); approve_pr refuses a wrong key, or the key
// under another start's name, without repeating the key. The approval
// itself is TestReviewerStartApprovalKeyCounts'.
func TestConnectorReviewerApprovalKey(t *testing.T) {
	t.Parallel()

	_, app := connectorApp(t, "write")
	withReviewerKey(t, app, "octo", 1)
	octo := connectorCtx("octo", 1)
	call := func(name, body string) (any, error) {
		t.Helper()
		for _, tl := range app.mcpTools(nil) {
			if tl.Name == name {
				return tl.Call(octo, json.RawMessage(body))
			}
		}
		t.Fatalf("no tool %s", name)
		return nil, nil
	}
	out, err := call("start_info", `{"start_id":"s-00000000a1","repo":"acme/app"}`)
	if err != nil {
		t.Fatal(err)
	}
	ans := out.(startInfoAnswer)
	key := ans.ApprovalKey
	if key == "" || strings.Contains(ans.RoleText, key) {
		t.Fatalf("approval key given %v, in the role text %v", key != "", key != "" && strings.Contains(ans.RoleText, key))
	}
	if !strings.Contains(ans.RoleText, "approval_key") {
		t.Fatal("the role text doesn't say how to use the approval key")
	}
	raw, _ := json.Marshal(ans)
	if !strings.Contains(string(raw), `"approval_key":"`+key+`"`) {
		t.Fatal("the answer doesn't carry approval_key")
	}
	for name, body := range map[string]string{
		"a wrong key":               `{"repo":"acme/app","agent":"rev-s-00000000a1","pr":42,"head":"abc123","key":"mpt_nope.x"}`,
		"another start's name":      `{"repo":"acme/app","agent":"rev-s-00000000b1","pr":42,"head":"abc123","key":"` + key + `"}`,
		"a name without a start ID": `{"repo":"acme/app","agent":"rev","pr":42,"head":"abc123","key":"` + key + `"}`,
	} {
		_, err := call("approve_pr", body)
		if err == nil || strings.Contains(err.Error(), key) || strings.Contains(err.Error(), "mpt_nope") {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Right after start_info, before the background call-in record is
	// saved (the start keeps no account), the key is taken (#2375 review;
	// this site has no pull request 42 to approve).
	if _, _, err := app.mcpApprovalKey(octo, "acme/app", "octo/rev-s-00000000a1", key); err != nil {
		t.Fatalf("the key right after start_info: %v", err)
	}
}

// #2375 review: through the connector, a reviewer launcher without
// runs_as gives its runs no approval key (they approve without one, as
// before), so the role text's "send it on every call" never breaks them.
func TestConnectorReviewerApprovalKeyNeedsRunsAs(t *testing.T) {
	t.Parallel()

	_, app := connectorApp(t, "write")
	db := withReviewerKey(t, app, "octo", 1)
	db.mu.Lock()
	l := db.saved["l-1"]
	l.RunsAs, l.RunsAsID = "", 0
	db.saved["l-1"] = l
	db.mu.Unlock()
	for _, tl := range app.mcpTools(nil) {
		if tl.Name != "start_info" {
			continue
		}
		out, err := tl.Call(connectorCtx("octo", 1), json.RawMessage(`{"start_id":"s-00000000a1","repo":"acme/app"}`))
		if err != nil {
			t.Fatal(err)
		}
		if out.(startInfoAnswer).ApprovalKey != "" {
			t.Fatal("a launcher without runs_as gave an approval key")
		}
		return
	}
	t.Fatal("no start_info tool")
}
