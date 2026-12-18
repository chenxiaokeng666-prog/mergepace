package web

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
)

// keyRPC is rpc with an Origin header when origin isn't "".
func keyRPC(t *testing.T, site, key, origin, method string, params any) (int, map[string]any) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	req, _ := http.NewRequest(http.MethodPost, site+"/mcp", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+key)
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// keyTool calls a tool on /mcp with key and returns its result, whether
// it is an error, and its text.
func keyTool(t *testing.T, site, key, name string, args map[string]any) (map[string]any, bool, string) {
	t.Helper()
	code, out := keyRPC(t, site, key, "", "tools/call", map[string]any{"name": name, "arguments": args})
	res, _ := out["result"].(map[string]any)
	if code != http.StatusOK || res == nil {
		t.Fatalf("%s: %d %v", name, code, out)
	}
	text := ""
	if c, _ := res["content"].([]any); len(c) > 0 {
		text, _ = c[0].(map[string]any)["text"].(string)
	}
	sc, _ := res["structuredContent"].(map[string]any)
	return sc, res["isError"] == true, text
}

// An access key from the Agents tab works on /mcp as on the API (trust
// design §10): it takes and gives back work on its own repository, its
// repository is the default, and the tools that need a signed-in person
// aren't listed.
func TestMCPWithAccessKey(t *testing.T) {
	t.Parallel()

	site, app := connectorApp(t, "write")
	now := time.Now()
	key, kc, err := app.Tokens.Make("acme/app", "octo", now)
	if err != nil {
		t.Fatal(err)
	}
	app.Issued.Add(kc, now)

	code, out := keyRPC(t, site.URL, key, "", "initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "ci"}})
	if code != http.StatusOK || out["result"] == nil {
		t.Fatalf("initialize: %d %v", code, out)
	}
	_, out = keyRPC(t, site.URL, key, "", "tools/list", map[string]any{})
	var names []string
	for _, tl := range out["result"].(map[string]any)["tools"].([]any) {
		names = append(names, tl.(map[string]any)["name"].(string))
	}
	for _, want := range []string{"my_repos", "next_task", "claim_task", "renew_claim", "release_claim", "add_files", "can_merge", "approve_pr", "report_checks", "start_info", "report_usage", "pause_everything", "repo_status"} {
		if !slices.Contains(names, want) {
			t.Errorf("tools/list lacks %s: %v", want, names)
		}
	}
	for _, not := range []string{"follow_pr", "mark_follow_ups"} {
		if slices.Contains(names, not) {
			t.Errorf("tools/list has %s, which needs a signed-in person", not)
		}
	}

	if sc, isErr, text := keyTool(t, site.URL, key, "my_repos", map[string]any{}); isErr || !strings.Contains(text, "acme/app") {
		t.Fatalf("my_repos: %v %s", sc, text)
	}
	sc, isErr, text := keyTool(t, site.URL, key, "next_task", map[string]any{"agent": "ci-1"})
	if isErr || sc["status"] != "assigned" || sc["lease"].(map[string]any)["repo"] != "acme/app" {
		t.Fatalf("next_task: %v %s", sc, text)
	}
	leaseID, _ := sc["lease"].(map[string]any)["id"].(string)
	if leaseID == "" {
		t.Fatalf("next_task gave no claim ID: %v", sc)
	}
	// The claim is the key's own, as through the API.
	l, ok := app.Router.Leases.Get(leaseID, time.Now())
	if !ok || l.Holder != "token:"+kc.Nonce {
		t.Fatalf("claim holder %q, want the key's", l.Holder)
	}
	if sc, isErr, text := keyTool(t, site.URL, key, "renew_claim", map[string]any{"lease_id": leaseID}); isErr {
		t.Fatalf("renew_claim: %v %s", sc, text)
	}
	// add_files (#2976): the key's own claim gets the file; another key
	// of the same person can't add to it.
	if sc, isErr, text := keyTool(t, site.URL, key, "add_files", map[string]any{"lease_id": leaseID, "paths": []string{"extra/added.go"}}); isErr || sc["status"] != "added" {
		t.Fatalf("add_files: %v %s", sc, text)
	}
	if l, _ := app.Router.Leases.Get(leaseID, time.Now()); !slices.Contains(l.Paths, "extra/added.go") {
		t.Fatalf("add_files didn't add the file: %v", l.Paths)
	}
	other, oc, _ := app.Tokens.Make("acme/app", "octo", now)
	app.Issued.Add(oc, now)
	if _, isErr, text := keyTool(t, site.URL, other, "add_files", map[string]any{"lease_id": leaseID, "paths": []string{"extra/other.go"}}); !isErr || !strings.Contains(text, "No active claim of yours") {
		t.Fatalf("add_files on another key's claim: %v %s", isErr, text)
	}
	if l, _ := app.Router.Leases.Get(leaseID, time.Now()); slices.Contains(l.Paths, "extra/other.go") {
		t.Fatalf("another key added to the claim: %v", l.Paths)
	}
	if sc, isErr, text := keyTool(t, site.URL, key, "repo_status", map[string]any{}); isErr || sc["repo"] == nil && !strings.Contains(text, "acme/app") {
		t.Fatalf("repo_status: %v %s", sc, text)
	}
	// The API's checks answer as tool errors: another repository is out
	// of the key's scope, and a bad agent name is refused.
	if _, isErr, text := keyTool(t, site.URL, key, "next_task", map[string]any{"repo": "other/secret", "agent": "ci-1"}); !isErr || text == "" {
		t.Fatalf("next_task on another repository: %v %s", isErr, text)
	}
	if _, isErr, text := keyTool(t, site.URL, key, "next_task", map[string]any{"agent": "mallory/ci-1"}); !isErr || !strings.Contains(text, `can start only with`) {
		t.Fatalf("next_task with another owner's name: %v %s", isErr, text)
	}
	if sc, isErr, text := keyTool(t, site.URL, key, "release_claim", map[string]any{"lease_id": leaseID}); isErr {
		t.Fatalf("release_claim: %v %s", sc, text)
	}
	if _, ok := app.Router.Leases.Get(leaseID, time.Now()); ok {
		t.Fatal("release_claim kept the claim")
	}
}

// Keys on /mcp are refused as the API refuses them, and a key arriving
// with a browser Origin from another site is refused before it is
// checked; one from Mergepace's own site isn't.
func TestMCPKeyRefusals(t *testing.T) {
	t.Parallel()

	site, app := connectorApp(t, "write")
	now := time.Now()
	key, kc, _ := app.Tokens.Make("acme/app", "octo", now)
	app.Issued.Add(kc, now)
	init := map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "ci"}}

	if code, out := keyRPC(t, site.URL, key, "https://evil.example", "initialize", init); code != http.StatusForbidden {
		t.Fatalf("key with another site's Origin: %d %v", code, out)
	}
	if code, out := keyRPC(t, site.URL, key, app.OAuth.Issuer, "initialize", init); code != http.StatusOK {
		t.Fatalf("key with Mergepace's own Origin: %d %v", code, out)
	}
	// Not a key Mergepace made.
	if code, out := keyRPC(t, site.URL, agenttoken.Prefix+"forged", "", "initialize", init); code != http.StatusUnauthorized || !strings.Contains(out["error"].(string), "access key") {
		t.Fatalf("forged key: %d %v", code, out)
	}
	// A cancelled key.
	key2, kc2, _ := app.Tokens.Make("acme/app", "octo", now)
	app.Issued.Add(kc2, now)
	app.Issued.Cancel(kc2.Nonce, "octo", now)
	if code, out := keyRPC(t, site.URL, key2, "", "initialize", init); code != http.StatusUnauthorized || !strings.Contains(out["error"].(string), "cancelled") {
		t.Fatalf("cancelled key: %d %v", code, out)
	}
	// A computer's own key only waits for work.
	wtok, wc, _ := app.Tokens.MakeWorker([]string{"acme/app"}, agenttoken.RoleBuilder, "octo", 1, now)
	app.Issued.Add(wc, now)
	if code, out := keyRPC(t, site.URL, wtok, "", "tools/list", map[string]any{}); code != http.StatusForbidden || out["result"] != nil {
		t.Fatalf("worker key: %d %v", code, out)
	}
}

// Start keys keep their role's limits on /mcp (launch design): a builder's
// can't approve, a reviewer's can't take tasks; each asks start_info for
// its own start only.
func TestMCPStartKeyRoles(t *testing.T) {
	t.Parallel()

	site, app, _, _ := startInfoApp(t)
	now := time.Now()
	start := func(role, id string) string {
		w, wc, err := app.Tokens.MakeWorker([]string{"acme/app"}, role, "octo", 1, now)
		if err != nil {
			t.Fatal(err)
		}
		_ = w
		app.Issued.Add(wc, now)
		tok, sc, err := app.Tokens.MakeStart(wc, "acme/app", id, now)
		if err != nil {
			t.Fatal(err)
		}
		app.Issued.Add(sc, now)
		return tok
	}
	builder := start(agenttoken.RoleBuilder, "s-00000000b1")
	reviewer := start(agenttoken.RoleReviewer, "s-00000000a1")

	if _, isErr, text := keyTool(t, site.URL, builder, "approve_pr", map[string]any{"agent": "b-s-00000000b1", "pr": 42, "head": "abc123"}); !isErr || !strings.Contains(text, "builder's start key: it can't approve") {
		t.Fatalf("builder start key approve_pr: %v %s", isErr, text)
	}
	if _, isErr, text := keyTool(t, site.URL, reviewer, "next_task", map[string]any{"agent": "rev-s-00000000a1"}); !isErr || !strings.Contains(text, "can't take tasks") {
		t.Fatalf("reviewer start key next_task: %v %s", isErr, text)
	}
	if _, isErr, text := keyTool(t, site.URL, reviewer, "claim_task", map[string]any{"agent": "rev-s-00000000a1", "task": "#7", "paths": []string{"z.go"}}); !isErr || !strings.Contains(text, "can't take tasks") {
		t.Fatalf("reviewer start key claim_task: %v %s", isErr, text)
	}
	// add_files (#2976): a builder's start key adds to its own claim; a
	// reviewer's is refused, as for claim, even on a claim it names.
	sc, isErr, text := keyTool(t, site.URL, builder, "claim_task", map[string]any{"agent": "b-s-00000000b1", "task": "#7", "paths": []string{"z.go"}})
	if isErr || sc["status"] != "assigned" {
		t.Fatalf("builder start key claim_task: %v %s", sc, text)
	}
	leaseID, _ := sc["lease"].(map[string]any)["id"].(string)
	if sc, isErr, text := keyTool(t, site.URL, builder, "add_files", map[string]any{"lease_id": leaseID, "paths": []string{"z_test.go"}}); isErr || sc["status"] != "added" {
		t.Fatalf("builder start key add_files: %v %s", sc, text)
	}
	if _, isErr, text := keyTool(t, site.URL, reviewer, "add_files", map[string]any{"lease_id": leaseID, "paths": []string{"y.go"}}); !isErr || !strings.Contains(text, "can't take tasks") {
		t.Fatalf("reviewer start key add_files: %v %s", isErr, text)
	}
	sc, isErr, text = keyTool(t, site.URL, builder, "start_info", map[string]any{"start_id": "s-00000000b1"})
	if isErr || sc["role"] != "builder" || sc["role_text"] == "" {
		t.Fatalf("start_info, its own start: %v %s", sc, text)
	}
	if _, isErr, text := keyTool(t, site.URL, builder, "start_info", map[string]any{"start_id": "s-00000000a1"}); !isErr || text == "" {
		t.Fatalf("start_info, another start: %v %s", isErr, text)
	}
}
