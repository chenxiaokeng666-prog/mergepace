package web

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/mergerule"
	"github.com/mergepace/mergepace/internal/settings"
)

// A setup pull request Mergepace opened on a mergepace/ branch (#2993) is a
// person's to merge, even in a repository whose rules let an agent's pull
// request merge with no one's approval, that lists its author as an agent
// and has no risky-files line: it needs 1 person's approval and never
// counts as a listed agent's, so Mergepace's own merging skips it.
func TestSetupPullRequestNeedsAPerson(t *testing.T) {
	t.Parallel()

	_, app, h := mergeSite(t)
	app.Settings.Base.Agents.Authors = []string{"octo"}
	p := mergerule.Policy{
		Rules:   []mergerule.Rule{{Name: "Agents", When: mergerule.Cond{OpenedBy: mergerule.ByAgent}, Then: mergerule.Outcome{Kind: mergerule.AgentMerges}}},
		Default: mergerule.Outcome{Kind: mergerule.AgentMerges},
	}
	st := settings.From("acme/app", app.Settings.Base)
	st.Merge, st.UpdatedAt = &p, time.Now()
	if err := app.Settings.Set(st); err != nil {
		t.Fatal(err)
	}
	decide := func(ref, reviews string) mergeAnswer {
		t.Helper()
		h.mu.Lock()
		h.ref, h.reviews = ref, reviews
		h.mu.Unlock()
		app.forgetMerge("acme/app")
		app.forgetPR("acme/app", 42)
		ans, err := app.decideMerge(context.Background(), "acme/app", 42)
		if err != nil {
			t.Fatalf("%s: %v", ref, err)
		}
		return ans
	}

	// The same pull request on an agent's branch merges by the rules.
	if ans := decide("claude/x", `[]`); !ans.Allowed || !ans.byAgent {
		t.Fatalf("agent's branch: allowed %v, byAgent %v (%s)", ans.Allowed, ans.byAgent, ans.Why)
	}
	// On a setup branch it waits for a person, and isn't an agent's.
	ans := decide("mergepace/usage-report", `[]`)
	if ans.Allowed || ans.byAgent {
		t.Fatalf("setup branch: allowed %v, byAgent %v (%s)", ans.Allowed, ans.byAgent, ans.Why)
	}
	if o := ans.Decision.Outcome; o.Kind != mergerule.People || o.People != 1 {
		t.Errorf("setup branch: outcome %+v, want 1 person", o)
	}
	// A person's approval lets a person merge it; Mergepace still doesn't.
	ans = decide("mergepace/usage-report", `[{"state":"APPROVED","commit_id":"abc123","user":{"login":"lead"}}]`)
	if !ans.Allowed || ans.byAgent {
		t.Fatalf("approved setup branch: allowed %v, byAgent %v (%s)", ans.Allowed, ans.byAgent, ans.Why)
	}
	if app.mergesItself(context.Background(), ans) {
		t.Error("mergesItself = true for a setup pull request")
	}
	// "mergepace/" alone isn't a setup branch.
	if mergerule.SetupBranch("mergepace/") || !mergerule.SetupBranch("mergepace/usage-report") {
		t.Error("SetupBranch")
	}
}

// #5085: "Require Mergepace's check" adds one audit event, only once GitHub
// took it; GitHub refusing adds none.
func TestRequireCheckIsAuditLogged(t *testing.T) {
	t.Parallel()

	srv, app, h, c := signedInMergeSite(t)
	press := func() int {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/r/acme/app/settings/merge/require", nil)
		req.Header.Set("Origin", srv.URL)
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	h.mu.Lock()
	h.ruleset = "403"
	h.mu.Unlock()
	if code := press(); code != http.StatusUnprocessableEntity {
		t.Fatalf("GitHub refusing: %d", code)
	}
	if n := len(kindEvents(app, events.CheckRequired)); n != 0 {
		t.Fatalf("a refused request added %d events", n)
	}
	h.mu.Lock()
	h.ruleset = ""
	h.mu.Unlock()
	if code := press(); code != http.StatusSeeOther {
		t.Fatalf("press: %d", code)
	}
	if got := kindEvents(app, events.CheckRequired); len(got) != 1 || got[0].Agent != "octo" || got[0].Detail != "" {
		t.Fatalf("events: %+v", got)
	}
}
