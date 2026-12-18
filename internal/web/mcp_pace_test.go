package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agentplan"
	"github.com/mergepace/mergepace/internal/dispatch"
	"github.com/mergepace/mergepace/internal/mcp"
	"github.com/mergepace/mergepace/internal/oauth"
	"github.com/mergepace/mergepace/internal/pace"
	"github.com/mergepace/mergepace/internal/route"
)

// While pull requests wait for a reviewer and no reviewer can be started,
// pace_reason doesn't say one more agent can work (#3145).
func TestPaceWithoutReviewer(t *testing.T) {
	t.Parallel()
	onTime := "pull requests are merging on time, so one more agent can work"
	same := "plenty of pull requests are already waiting to be merged, so the number of agents stays the same"
	need := agentplan.Plan{Reviewers: agentplan.Line{Role: "reviewer", Need: 2}}
	blocked := dispatch.HeldReason{Why: "No reviewer can be started for acme/app: Reviewer is paused.", Code: dispatch.HoldNoLauncher, Role: dispatch.RoleReviewer}
	noneAtAll := dispatch.HeldReason{Why: "no launcher is working: Reviewer is paused.", Code: dispatch.HoldNoLauncher}
	tierOnly := dispatch.HeldReason{Why: "No reviewer can be started for acme/app: the work needs a strong agent and no reviewer launcher of that tier or stronger is working. Give a launcher that tier on the Agents page.",
		Code: dispatch.HoldNoLauncher, Role: dispatch.RoleReviewer, PR: 7}
	builders := dispatch.HeldReason{Why: "No builder can be started for acme/app: Builder is paused.", Code: dispatch.HoldNoLauncher, Role: dispatch.RoleBuilder}
	for _, c := range []struct {
		name   string
		reason string
		held   []dispatch.HeldReason
		plan   agentplan.Plan
		want   string
	}{
		{"no reviewer can start", onTime, []dispatch.HeldReason{blocked}, need, pace.NoReviewerReason},
		{"no launcher works", onTime, []dispatch.HeldReason{noneAtAll}, need, pace.NoReviewerReason},
		{"a reason that adds none", same, []dispatch.HeldReason{blocked}, need, same},
		{"nothing waits for a reviewer", onTime, []dispatch.HeldReason{blocked}, agentplan.Plan{}, onTime},
		{"only a tier", onTime, []dispatch.HeldReason{tierOnly}, need, onTime},
		{"only builders", onTime, []dispatch.HeldReason{builders}, need, onTime},
		{"nothing held", onTime, nil, need, onTime},
	} {
		if got := paceWithoutReviewer(c.reason, c.held, c.plan); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// The release rule (#161) ends an assigned task's instructions and is
// never sent on its own for a result that isn't assigned.
func TestWithRelease(t *testing.T) {
	t.Parallel()

	assigned := route.Result{Status: route.Assigned}
	if got := withRelease(route.Result{Status: route.Wait}, ""); got != "" {
		t.Fatalf("no instructions on a wait became %q", got)
	}
	if got := withRelease(assigned, "Do #6."); got != "Do #6. "+releaseRule {
		t.Fatalf("got %q", got)
	}
	// No settings store: the instructions are empty, the rule still comes.
	if got := withRelease(assigned, ""); got != releaseRule {
		t.Fatalf("assigned with no instructions: %q, want the release rule alone", got)
	}
}

// With no settings store, an assigned next_task and claim_task answer still
// ends with the release rule.
func TestReleaseRuleWithoutSettings(t *testing.T) {
	t.Parallel()

	_, app := connectorApp(t, "write")
	app.Settings = nil
	octo := context.WithValue(context.Background(), mcpUserKey{}, &oauth.User{Login: "octo", ID: 1})
	for _, c := range []struct {
		tool string
		args string
	}{
		{"next_task", `{"repo":"acme/app","agent":"b1"}`},
		{"claim_task", `{"repo":"acme/app","agent":"b2","task":"fix-login","paths":["docs/login.md"]}`},
	} {
		for _, tool := range app.mcpTools(httptest.NewRequest("POST", "/mcp", nil)) {
			if tool.Name != c.tool {
				continue
			}
			out, err := tool.Call(octo, json.RawMessage(c.args))
			if err != nil {
				t.Fatalf("%s: %v", c.tool, err)
			}
			j, _ := json.Marshal(out)
			var got struct {
				Status       string `json:"status"`
				Instructions string `json:"instructions"`
			}
			json.Unmarshal(j, &got)
			if got.Status != "assigned" || got.Instructions != releaseRule {
				t.Fatalf("%s: %s, want assigned with the release rule alone", c.tool, j)
			}
		}
	}
}

// A sign-in with no account ID can't take work: its claims would have no
// holder, so an access key of the same login could renew or release them.
func TestTakingWorkNeedsAnAccountID(t *testing.T) {
	t.Parallel()

	_, app := connectorApp(t, "write")
	noID := context.WithValue(context.Background(), mcpUserKey{}, &oauth.User{Login: "octo"})
	for _, tool := range app.mcpTools(httptest.NewRequest("POST", "/mcp", nil)) {
		args := `{"repo":"acme/app","agent":"b1"}`
		switch tool.Name {
		case "next_task":
		case "claim_task":
			args = `{"repo":"acme/app","agent":"b1","task":"x","paths":["a.go"]}`
		default:
			continue
		}
		_, err := tool.Call(noID, json.RawMessage(args))
		var ue *mcp.UserError
		if !errors.As(err, &ue) || !strings.Contains(ue.Msg, "Sign in again") {
			t.Fatalf("%s with no account ID: %v, want \"Sign in again\"", tool.Name, err)
		}
	}
	if n := len(app.Router.Leases.AllActive(time.Now())); n != 0 {
		t.Fatalf("%d claims made without an account ID", n)
	}
}
