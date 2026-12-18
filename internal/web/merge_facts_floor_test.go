package web

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/mergerule"
)

// The server's minimum (#205): a repository whose own rules put "Risky
// files" before "Tests not passing" still can't merge with failing tests,
// with saved settings or without a database; lock: {merge: {mode: open}}
// in the server's file turns the minimum off.
func TestServerFloorBlocksFailingTests(t *testing.T) {
	t.Parallel()

	riskyFirst := mergerule.Policy{
		Rules: []mergerule.Rule{
			{Name: mergerule.LineRisky, When: mergerule.Cond{Touches: []string{"web/**"}}, Then: mergerule.Outcome{Kind: mergerule.AgentMerges}},
			{Name: mergerule.LineTests, When: mergerule.Cond{CI: mergerule.NotPassing}, Then: mergerule.Outcome{Kind: mergerule.Never}},
		},
		Default: mergerule.Outcome{Kind: mergerule.AgentMerges},
	}
	for _, c := range []struct {
		name       string
		noDatabase bool
		lock       *config.Lock
		ci         string
		allowed    bool
	}{
		{name: "saved settings, failing tests", ci: "failure"},
		{name: "no database, failing tests", noDatabase: true, ci: "failure"},
		{name: "saved settings, passing tests", ci: "success", allowed: true},
		{name: "minimum turned off", lock: &config.Lock{Merge: config.MergeLock{Mode: config.LockOpen}}, ci: "failure", allowed: true},
		{name: "minimum turned off, no database", noDatabase: true, lock: &config.Lock{Merge: config.MergeLock{Mode: config.LockOpen}}, ci: "failure", allowed: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			srv, app, h := mergeSite(t)
			app.Config.Merge = riskyFirst
			if c.lock != nil {
				app.Config.Lock = *c.lock
			}
			if c.noDatabase {
				app.Settings = nil
			} else {
				app.Settings.Base = app.Config
			}
			h.mu.Lock()
			h.ci = c.ci
			h.mu.Unlock()
			code, out := canMerge(t, srv.URL, 42)
			if code != http.StatusOK || out["allowed"] != c.allowed {
				t.Fatalf("%d %v", code, out)
			}
			if c.allowed {
				// The repository's own line decides when every set allows it.
				if out["rule_name"] != mergerule.LineRisky || strings.Contains(str(out["why"]), "minimum") {
					t.Fatalf("allowed: %v", out)
				}
				return
			}
			kind := out["outcome"].(map[string]any)["kind"]
			if kind != mergerule.Never || out["rule_name"] != mergerule.LineTests ||
				!strings.Contains(str(out["why"]), "from this server's minimum") || out["waits_for_ci"] != true {
				t.Fatalf("failing tests: %v", out)
			}
		})
	}
}

// The server's minimum is decided with its own facts: the repository's
// trusted reviewer accounts count only when the server trusts them too, its
// risky files are added to the server's, and the server's agent detection
// counts.
func TestFloorFacts(t *testing.T) {
	t.Parallel()

	f := mergerule.Facts{Reviewers: []string{"coderabbitai[bot]", "rev/reviewer (through Mergepace)", "trusted[bot]"}, RiskyFiles: []string{"own/**"}}
	repo := mergerule.Policy{Rules: []mergerule.Rule{{Name: "Risky files", When: mergerule.Cond{Touches: []string{"billing/**"}}, Then: mergerule.Outcome{Kind: mergerule.People}}}}
	who := &prWho{serverAgent: true, trustedCounted: []string{"coderabbitai[bot]", "trusted[bot]"}}
	ff := floorFacts(f, repo, []string{"Trusted[bot]"}, who)
	if want := []string{"rev/reviewer (through Mergepace)", "trusted[bot]"}; !slices.Equal(ff.Reviewers, want) {
		t.Errorf("reviewers %v, want %v", ff.Reviewers, want)
	}
	if !ff.ByAgent {
		t.Error("the server's agent detection doesn't count")
	}
	for _, p := range []string{"own/**", "billing/**", mergerule.Sensitive[0]} {
		if !slices.Contains(ff.RiskyFiles, p) {
			t.Errorf("risky files %v lack %s", ff.RiskyFiles, p)
		}
	}
	if len(f.Reviewers) != 3 {
		t.Errorf("f changed: %v", f.Reviewers)
	}
}
