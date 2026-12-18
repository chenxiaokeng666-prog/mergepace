package web

import (
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/mergerule"
)

// An agent's pull request that needs a person and names no task Mergepace
// can find gets a check that says to approve it on GitHub, never to allow
// a task (#4871): the decision reads needsPersonFacts' noTask. One for a
// task that can be allowed keeps saying to allow it.
func TestNeedsPersonNoTaskNeeds(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ name, body string }{
		{"no task", ""},
		{"part of", "Part of #54"},
		{"a task Mergepace can't find", "Fixes #99"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			app, h, _, _, _ := needsPersonSite(t, config.IdeasDecide, `[{"filename":"AGENTS.md"}]`)
			h.mu.Lock()
			h.body = tc.body
			h.mu.Unlock()
			ans := decide42(t, app)
			if ans.Allowed || ans.Name != mergerule.NeedsPersonLine || !ans.facts.NeedsPersonNoTask || ans.Needs != mergerule.NeedsPersonNoTaskNeeds {
				t.Fatalf("%+v (no task %v)", ans.Decision, ans.facts.NeedsPersonNoTask)
			}
			if strings.Contains(ans.Why, "allowed") || !strings.Contains(ans.Why, "names no task") {
				t.Errorf("why: %s", ans.Why)
			}
		})
	}

	app, _, _, _, _ := needsPersonSite(t, config.IdeasDecide, `[{"filename":"AGENTS.md"}]`)
	if ans := decide42(t, app); ans.facts.NeedsPersonNoTask || ans.Needs != mergerule.NeedsPersonNeeds || !strings.Contains(ans.Why, "no person allowed #54") {
		t.Errorf("a task to allow: %+v", ans.Decision)
	}
}
