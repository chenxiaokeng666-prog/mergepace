package web

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/ghapp"
	"github.com/mergepace/mergepace/internal/orglimits"
)

// #2976: with a key on /mcp, the organization's calls cap is counted per
// tool call once the tool is known, so pause_everything gets through a
// runaway as POST /api/v1/pause does; other tools are still refused.
func TestMCPKeyPauseGetsThroughOrgCallsCap(t *testing.T) {
	t.Parallel()

	app, u, _ := launcherServer(t)
	site := strings.TrimSuffix(u, "/api/v1/launchers")
	l := orglimits.From(config.OrgLimits{CallsPerMinute: new(1)})
	app.limits().caps = &l
	key := agentToken(t, app, "acme/app")
	if _, isErr, text := keyTool(t, site, key, "repo_status", map[string]any{}); isErr {
		t.Fatalf("under the cap: %s", text)
	}
	if _, isErr, text := keyTool(t, site, key, "repo_status", map[string]any{}); !isErr || !strings.Contains(text, msgTooManyOrgCalls("acme")) {
		t.Fatalf("over the cap: %v %s", isErr, text)
	}
	for i := range 2 {
		if sc, isErr, text := keyTool(t, site, key, "pause_everything", map[string]any{}); isErr || sc["paused"] != true {
			t.Fatalf("pause_everything %d over the organization's cap: %v %s", i+1, sc, text)
		}
	}
	if !app.StartsPaused("acme/app") {
		t.Fatal("not paused")
	}
	if _, isErr, text := keyTool(t, site, key, "next_task", map[string]any{"agent": "b1"}); !isErr || !strings.Contains(text, msgTooManyOrgCalls("acme")) {
		t.Fatalf("another tool after pausing: %v %s", isErr, text)
	}
}

// #2976: a server with access keys but without the connector's sign-in
// (no GitHub App) answers /mcp for a key; a request without a key, or
// with a browser Origin, still gets the connector-off answer or is
// refused.
func TestMCPKeyWithoutConnector(t *testing.T) {
	t.Parallel()

	app, srv := tokenServer(t)
	if app.mcpOn() {
		t.Fatal("the connector is on; this test needs it off")
	}
	key := agentToken(t, app, "acme/app")
	init := map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "ci"}}
	if code, out := keyRPC(t, srv.URL, key, "", "initialize", init); code != http.StatusOK || out["result"] == nil {
		t.Fatalf("initialize with a key: %d %v", code, out)
	}
	sc, isErr, text := keyTool(t, srv.URL, key, "next_task", map[string]any{"agent": "ci-1"})
	if isErr || sc["status"] == nil {
		t.Fatalf("next_task with a key: %v %s", sc, text)
	}
	if code, _ := keyRPC(t, srv.URL, key, "https://evil.example", "initialize", init); code != http.StatusForbidden {
		t.Fatalf("a key with a browser Origin: %d, want 403", code)
	}
	for name, auth := range map[string]string{"no key": "", "a connector token": "Bearer abc", "a forged key": "Bearer " + agenttoken.Prefix + "forged"} {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`))
		req.Header.Set("Content-Type", "application/json")
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if name == "a forged key" {
			// Checked as the API checks keys.
			if resp.StatusCode != http.StatusUnauthorized {
				t.Errorf("%s: %d %s, want 401", name, resp.StatusCode, b)
			}
			continue
		}
		if resp.StatusCode != http.StatusNotFound || strings.TrimSpace(string(b)) != mcpOff {
			t.Errorf("%s: %d %s, want 404 %q", name, resp.StatusCode, b, mcpOff)
		}
	}
}

// #3167: approve_pr's refusal of an approval sent without a key from an
// account that claimed tasks asks the run to name start_info's
// approval_key_missing on the pull request; the approval still doesn't
// count.
func TestConnectorApproveNoKeyNamesWhy(t *testing.T) {
	t.Parallel()

	_, app, _ := reviewerKeySite(t, "octo", 1)
	// The connector checks access through the GitHub App.
	app.App = ghapp.New(99, testAppKey(t), app.GitHub.BaseURL)
	app.App.HTTP = app.GitHub.HTTP
	for _, tl := range app.mcpTools(nil) {
		if tl.Name != "approve_pr" {
			continue
		}
		_, err := tl.Call(connectorCtx("octo", 1), json.RawMessage(`{"repo":"acme/app","agent":"rev-s-00000000a1","pr":42,"head":"abc123"}`))
		if err == nil || !strings.Contains(err.Error(), errAccountClaimed.msg) || !strings.Contains(err.Error(), approveNoKeySent) {
			t.Fatalf("approve_pr without a key: %v", err)
		}
		if !strings.Contains(approveNoKeySent, "approval_key_missing") {
			t.Fatalf("the refusal doesn't name approval_key_missing: %q", approveNoKeySent)
		}
		return
	}
	t.Fatal("no approve_pr tool")
}
