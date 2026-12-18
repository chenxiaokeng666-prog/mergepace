package web

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/agentrules"
	"github.com/mergepace/mergepace/internal/route"
	"github.com/mergepace/mergepace/internal/settings"
)

// guideRules is a repository rule about code in internal/** that names the
// handbook.
func guideRules(t *testing.T, app *Server, appliesTo ...string) {
	t.Helper()
	if _, _, err := app.Settings.Update("acme/app", func(st *settings.Settings) {
		st.AgentRules = []agentrules.Block{{Title: "Use the shared client", Text: "Calls go through the shared client.",
			Principle: agentrules.Principle{ID: "p1", CheckedBy: agentrules.ByReviewer, WhenFails: agentrules.Warn,
				AppliesTo: appliesTo, References: []string{refHandbook.Ref()}}}}
	}); err != nil {
		t.Fatal(err)
	}
}

func principleRefs(t *testing.T, rp rulesPart) []agentrules.RuleReference {
	t.Helper()
	for _, r := range rp.Rules {
		if r.Title == "Use the shared client" {
			return r.References
		}
	}
	t.Fatal("principle not in the answer")
	return nil
}

// A principle's references are sent only when the task touches its applies
// to, and rules_version doesn't depend on the task.
func TestPrincipleReferencesOnlyWhenTouched(t *testing.T) {
	t.Parallel()
	app, _ := refsApp(t, "write")
	guideRules(t, app, "internal/**")
	ctx := connectorCtx("octo", 1)

	code := app.rulesForPaths(ctx, "acme/app", []string{"internal/web/api.go"}, true)
	refs := principleRefs(t, code)
	if len(refs) != 1 || refs[0].ID != 7 || refs[0].Title != "Handbook" || refs[0].Pin != "aaa111" {
		t.Fatalf("a code task got %+v", refs)
	}
	docs := app.rulesForPaths(ctx, "acme/app", []string{"docs/guide/**"}, true)
	if refs := principleRefs(t, docs); len(refs) != 0 {
		t.Fatalf("a docs task got %+v", refs)
	}
	if code.RulesVersion != docs.RulesVersion {
		t.Fatal("rules_version differs from one task to the next")
	}
	if b, err := json.Marshal(code); err != nil || strings.Contains(string(b), "Ship small") {
		t.Fatalf("text sent: %v", err)
	}
	// No task (a merge or approval): every principle lists its references.
	if refs := principleRefs(t, app.rulesFor(ctx, "acme/app")); len(refs) != 1 {
		t.Fatalf("without a task: %+v", refs)
	}
	// No applies to: every file.
	guideRules(t, app)
	if refs := principleRefs(t, app.rulesForPaths(ctx, "acme/app", []string{"docs/x.md"}, true)); len(refs) != 1 {
		t.Fatalf("no applies to: %+v", refs)
	}
}

// A reference's new pin (a change to the referenced file) changes
// rules_version, and a principle naming a reference the level lacks is
// refused on save.
func TestPrincipleReferencePinMovesVersion(t *testing.T) {
	t.Parallel()
	app, db := refsApp(t, "write")
	guideRules(t, app, "internal/**")
	ctx := connectorCtx("octo", 1)
	before := app.rulesFor(ctx, "acme/app").RulesVersion
	db.mu.Lock()
	db.repo[0].Pin = "ccc333"
	db.mu.Unlock()
	if app.rulesFor(ctx, "acme/app").RulesVersion == before {
		t.Fatal("a moved pin didn't change rules_version")
	}

	_, _, err := app.Settings.Update("acme/app", func(st *settings.Settings) {
		b := st.AgentRules[0]
		b.References = []string{"web:https://docs.example.com/missing"}
		st.AgentRules = []agentrules.Block{b}
	})
	if err == nil || !strings.Contains(err.Error(), "doesn't list") {
		t.Fatalf("an unlisted reference on save: %v", err)
	}
}

// A held rules_version never hides a principle's references from a task that
// touches it: the version is the same for every task, the references aren't.
func TestPrincipleReferencesSurviveUnchangedRules(t *testing.T) {
	t.Parallel()
	app, _ := refsApp(t, "write")
	guideRules(t, app, "internal/**")
	ctx := connectorCtx("octo", 1)
	task := func(path string) route.Result {
		return route.Result{Status: route.Assigned, Task: &route.Task{Paths: []string{path}}}
	}
	docs := app.assignedRules(ctx, "acme/app", task("docs/guide/**"), "")
	if docs.RulesUnchanged || len(principleRefs(t, docs)) != 0 {
		t.Fatalf("docs task: %+v", docs)
	}
	code := app.assignedRules(ctx, "acme/app", task("internal/web/api.go"), docs.RulesVersion)
	if code.RulesUnchanged || len(principleRefs(t, code)) != 1 {
		t.Fatalf("a code task after a docs task, same rules_version: unchanged=%v refs=%v", code.RulesUnchanged, code.Rules)
	}
}
