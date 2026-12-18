package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agents"
	"github.com/mergepace/mergepace/internal/ghapp"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/lease"
	"github.com/mergepace/mergepace/internal/mcp"
	"github.com/mergepace/mergepace/internal/oauth"
)

// can_merge on the connector records login/name as the agent and the login
// in Detail; without a name, the login stands for the agent (#227).
func TestConnectorCanMergeRecordsTheAgent(t *testing.T) {
	t.Parallel()

	_, app, _ := mergeSite(t)
	app.perms = permsFrom(map[string]permEntry{permKey("octo", 1, "acme/app", false): {perm: "write", at: app.Now()}})
	octo := context.WithValue(context.Background(), mcpUserKey{}, &oauth.User{Login: "octo", ID: 1})
	var tool mcp.Tool
	for _, tl := range app.mcpTools(httptest.NewRequest(http.MethodPost, "/mcp", nil)) {
		if tl.Name == "can_merge" {
			tool = tl
		}
	}
	if _, ok := tool.InputSchema["properties"].(map[string]any)["agent"]; !ok {
		t.Fatalf("can_merge's input schema has no agent: %v", tool.InputSchema)
	}
	call := func(args string) error {
		app.forgetPR("acme/app", 42)
		_, err := tool.Call(octo, json.RawMessage(args))
		return err
	}
	if err := call(`{"repo":"acme/app","pr":42,"agent":"reviewer-1"}`); err != nil {
		t.Fatal(err)
	}
	if err := call(`{"repo":"acme/app","pr":42}`); err != nil {
		t.Fatal(err)
	}
	// A refused name says the agent can be left out.
	if err := call(`{"repo":"acme/app","pr":42,"agent":"` + strings.Repeat("a", maxAgentName+1) + `"}`); err == nil || !strings.Contains(err.Error(), "optional here: leave it out") {
		t.Fatalf("an over-long name: %v", err)
	}
	want := []string{"octo/reviewer-1|not_yet octo", "octo|not_yet octo"}
	if got := canMergeEvents(app); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("events %v, want %v", got, want)
	}
}

// A connector can_merge is a read: only a reviewer start's name (#3439),
// from a login with write access, is added to Agents seen. Any other name
// (one without a start ID, a builder start's), read access alone, or a
// write check that fails, adds nothing (so it can't fill the list and push
// out a name waiting for Accept) and is only news for the agent's claims
// (#1641).
func TestConnectorCanMergeSeenNeedsWrite(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name, perm string
		listed     bool
	}{
		{"read access", "read", false},
		{"check fails", "outage", false},
		{"write access", "write", true},
		{"admin", "admin", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			_, app, h := mergeSite(t)
			st := &agents.Memory{}
			app.SeenAgents = &agents.Book{Store: st}
			withConnectorApp(t, app)
			// Both pickRepo's read check and the Agents-seen check use the
			// kept answer (#1643): c.perm, or "read" while GitHub can't
			// answer (a kept read lists nothing).
			kept := c.perm
			if kept == "outage" {
				kept = "read"
			}
			app.perms = permsFrom(map[string]permEntry{permKey("octo", 1, "acme/app", false): {perm: kept, at: app.Now()}})
			h.mu.Lock()
			h.octo = c.perm
			h.mu.Unlock()
			ctx := context.Background()
			waiting := agents.Sighting{Name: "rival/waiting"}
			if _, err := app.SeenAgents.Note(ctx, "acme/app", waiting, time.Now()); err != nil {
				t.Fatal(err)
			}
			octo := context.WithValue(ctx, mcpUserKey{}, &oauth.User{Login: "octo", ID: 1})
			var tool mcp.Tool
			for _, tl := range app.mcpTools(httptest.NewRequest(http.MethodPost, "/mcp", nil)) {
				if tl.Name == "can_merge" {
					tool = tl
				}
			}
			start := time.Now().Add(-time.Hour)
			app.Launch.Store = &fakeLaunchers{saved: map[string]launcher.Launcher{}, starts: []launcher.Start{
				{ID: "s-00000000a1", Repo: "acme/app", Role: launcher.RoleReviewer, Rule: "review", At: start},
				{ID: "s-00000000b1", Repo: "acme/app", Role: launcher.RoleBuilder, Rule: "new_work", At: start},
			}}
			own, _ := app.Router.Leases.GrantBy("acme/app", "octo/b1", lease.AccountHolder(1), "#8", nil, 2*time.Hour, start)
			call := func(agent string) mergeAnswer {
				t.Helper()
				app.forgetPR("acme/app", 42)
				out, err := tool.Call(octo, json.RawMessage(`{"repo":"acme/app","pr":42,"agent":"`+agent+`"}`))
				if err != nil {
					t.Fatalf("can_merge as %s: %v", agent, err)
				}
				return out.(canMergeRules).mergeAnswer
			}
			// Without a name nothing is checked: the answer to match.
			want0 := call("")
			first := call("b1")
			if first.Head != want0.Head || !reflect.DeepEqual(first.Decision, want0.Decision) {
				t.Fatalf("answer with a name %+v, without %+v", first, want0)
			}
			if got, _ := app.Router.Leases.Get(own.ID, time.Now()); !got.LastSeen.After(start) {
				t.Fatalf("the agent's own claim got no news: last seen %v", got.LastSeen)
			}
			n := 1
			if !c.listed {
				// The attack: more names than the list keeps.
				for ; n <= agents.MaxPerRepo; n++ {
					call(fmt.Sprintf("junk-%d", n))
				}
			}
			call("b1")
			call("builder-s-00000000b1")
			call("reviewer-s-00000000a1")
			seen, err := st.AgentsSeen(ctx, "acme/app")
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, a := range seen {
				names = append(names, a.Name)
			}
			want := []string{"rival/waiting"}
			if c.listed {
				want = []string{"octo/reviewer", "rival/waiting"} // its stable name
			}
			if !sameNames(names, want) {
				t.Fatalf("agents seen %v (after %d calls), want %v", names, n, want)
			}
		})
	}
}

// withConnectorApp gives mergeSite's app the GitHub App the connector
// needs, on the same fake GitHub: octo's access is h.octo there.
func withConnectorApp(t *testing.T, app *Server) {
	t.Helper()
	app.App = ghapp.New(1, testAppKey(t), app.GitHub.BaseURL)
}

// sameNames: a and b hold the same names, in any order.
func sameNames(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	left := map[string]int{}
	for _, x := range a {
		left[x]++
	}
	for _, x := range b {
		if left[x] == 0 {
			return false
		}
		left[x]--
	}
	return true
}

// can_merge on the connector records the phase line once, like the API
// and the merge check: asking again with the same answer adds nothing.
func TestConnectorCanMergeRecordsThePhase(t *testing.T) {
	t.Parallel()

	_, app, _ := mergeSite(t)
	app.perms = permsFrom(map[string]permEntry{permKey("octo", 1, "acme/app", false): {perm: "write", at: app.Now()}})
	octo := context.WithValue(context.Background(), mcpUserKey{}, &oauth.User{Login: "octo", ID: 1})
	var tool mcp.Tool
	for _, tl := range app.mcpTools(httptest.NewRequest(http.MethodPost, "/mcp", nil)) {
		if tl.Name == "can_merge" {
			tool = tl
		}
	}
	for i := 0; i < 2; i++ {
		app.forgetPR("acme/app", 42)
		if _, err := tool.Call(octo, json.RawMessage(`{"repo":"acme/app","pr":42,"agent":"reviewer-1"}`)); err != nil {
			t.Fatal(err)
		}
	}
	// The default rules (only_docs since #137; low_risk's line 5 before)
	// make #42 wait for a reviewer agent, from "Everything else".
	want := []string{"review_agent abc123 0 default"}
	if got := phaseEvents(app); !reflect.DeepEqual(got, want) {
		t.Fatalf("pr_phase %v, want %v", got, want)
	}
}

// Any connector call naming the claim's agent is news (#78): repo_status
// with an agent name keeps its claim; a claim of the same name that another
// account made doesn't count it.
func TestConnectorCallsAreNews(t *testing.T) {
	t.Parallel()

	_, app := connectorApp(t, "write")
	start := time.Now().Add(-30 * time.Minute)
	mine, _ := app.Router.Leases.GrantBy("acme/app", "octo/b1", lease.AccountHolder(1), "#6", []string{"a.go"}, time.Hour, start)
	theirs, _ := app.Router.Leases.GrantBy("acme/app", "octo/b1", lease.AccountHolder(2), "#5", []string{"b.go"}, time.Hour, start)
	var status mcp.Tool
	for _, tl := range app.mcpTools(httptest.NewRequest("POST", "/mcp", nil)) {
		if tl.Name == "repo_status" {
			status = tl
		}
	}
	if _, ok := status.InputSchema["properties"].(map[string]any)["agent"]; !ok {
		t.Fatalf("repo_status's input schema has no agent: %v", status.InputSchema)
	}
	octo := context.WithValue(context.Background(), mcpUserKey{}, &oauth.User{Login: "octo", ID: 1})
	if _, err := status.Call(octo, json.RawMessage(`{"repo":"acme/app","agent":"b1"}`)); err != nil {
		t.Fatal(err)
	}
	got, _ := app.Router.Leases.Get(mine.ID, time.Now())
	if !got.LastSeen.After(start) || got.Expires.Sub(got.LastSeen) != routerTTL(t, app.Router, "acme/app") {
		t.Fatalf("after repo_status: %+v, want seen now and lasting the claim length", got)
	}
	if got, _ := app.Router.Leases.Get(theirs.ID, time.Now()); !got.LastSeen.Equal(start) {
		t.Fatalf("another account's claim moved to %v", got.LastSeen)
	}
	// Without an agent name nothing is news, not even for a claim under
	// the login alone.
	bare, _ := app.Router.Leases.GrantBy("acme/app", "octo", lease.AccountHolder(1), "#4", []string{"c.go"}, time.Hour, start)
	if _, err := status.Call(octo, json.RawMessage(`{"repo":"acme/app"}`)); err != nil {
		t.Fatal(err)
	}
	for _, l := range []lease.Lease{bare, theirs} {
		if got, _ := app.Router.Leases.Get(l.ID, time.Now()); !got.LastSeen.Equal(start) {
			t.Fatalf("repo_status without an agent moved %s's claim to %v", l.Agent, got.LastSeen)
		}
	}
}
