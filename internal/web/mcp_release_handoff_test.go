package web

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/mcp"
	"github.com/mergepace/mergepace/internal/oauth"
)

// release_claim with pushed_branch through the connector (#6265) saves the
// hand-off the same as the API does (see TestAPIReleaseSavesPushedBranch),
// and refuses what the API refuses: a branch Mergepace didn't name, a
// save that fails, and a server with no store. A refusal keeps the claim.
func TestConnectorReleaseSavesPushedBranch(t *testing.T) {
	t.Parallel()
	_, app := connectorApp(t, "write")
	octo := context.WithValue(context.Background(), mcpUserKey{}, &oauth.User{Login: "octo", ID: 1})
	tools := map[string]mcp.Tool{}
	for _, tool := range app.mcpTools(httptest.NewRequest("POST", "/mcp", nil)) {
		tools[tool.Name] = tool
	}
	// tool calls a connector tool and returns its answer as a map.
	tool := func(name string, args map[string]any) (map[string]any, error) {
		t.Helper()
		b, _ := json.Marshal(args)
		out, err := tools[name].Call(octo, b)
		if err != nil {
			return nil, err
		}
		j, _ := json.Marshal(out)
		var got map[string]any
		if err := json.Unmarshal(j, &got); err != nil {
			t.Fatalf("%s answer: %v", name, err)
		}
		return got, nil
	}

	next, err := tool("next_task", map[string]any{"repo": "acme/app", "agent": "b1"})
	if err != nil || next["status"] != "assigned" {
		t.Fatalf("next_task: %v %v", next, err)
	}
	branch, _ := next["branch"].(string)
	leaseID := next["lease"].(map[string]any)["id"].(string)
	if branch == "" {
		t.Fatalf("next_task named no branch: %v", next)
	}
	release := func(extra map[string]any) (map[string]any, error) {
		args := map[string]any{"lease_id": leaseID}
		for k, v := range extra {
			args[k] = v
		}
		return tool("release_claim", args)
	}
	// stillHeld checks the claim survived a refused release.
	stillHeld := func(t *testing.T) {
		t.Helper()
		if _, ok := app.Router.Leases.Get(leaseID, time.Now()); !ok {
			t.Fatal("a refused release gave the claim back")
		}
	}

	// No store on this server: refused, the claim kept.
	if _, err := release(map[string]any{"pushed_branch": branch}); err == nil || !strings.Contains(err.Error(), "Your claim is kept") {
		t.Fatalf("release with no store: %v, want refused with the claim kept", err)
	}
	stillHeld(t)

	h := &memHandoffs{}
	app.Router.Handoffs = h
	for _, bad := range []string{"other/branch", branch + "-x", branch + "-1", "a..b"} {
		if _, err := release(map[string]any{"pushed_branch": bad}); err == nil {
			t.Errorf("release with pushed_branch %q: %v, want refused", bad, err)
		}
	}
	if _, err := release(map[string]any{"pushed_branch": branch, "reason": "no_docs_needed"}); err == nil {
		t.Error("pushed_branch with a reason was taken")
	}
	if len(h.saved()) != 0 {
		t.Fatalf("refused releases saved %+v", h.saved())
	}
	stillHeld(t)

	// A failing store refuses the release and keeps the claim.
	h.fail = true
	if _, err := release(map[string]any{"pushed_branch": branch}); err == nil || len(h.saved()) != 0 {
		t.Fatalf("release on a failing store: %v, saved %+v", err, h.saved())
	}
	stillHeld(t)
	h.fail = false

	// The named branch numbered after is saved, and the claim given back.
	got, err := release(map[string]any{"pushed_branch": branch + "-2", "why": "the code host refused the pull request"})
	if err != nil || got["status"] != "released" || got["pushed_branch"] != branch+"-2" {
		t.Fatalf("release: %v %v", got, err)
	}
	saved := h.saved()
	if len(saved) != 1 || saved[0].Branch != branch+"-2" || saved[0].Why != "the code host refused the pull request" {
		t.Fatalf("saved %+v", saved)
	}
	if _, ok := app.Router.Leases.Get(leaseID, time.Now()); ok {
		t.Fatal("the claim is still held after the release")
	}
}
