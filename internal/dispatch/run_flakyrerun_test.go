package dispatch

import (
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/launcher"
)

// The runner reads from the events log whether CI failed again after the
// re-run a flaky report asked for (#6561): before that, no builder; after
// it, one starts as usual.
func TestRunFlakyRerunWaitsForTheResult(t *testing.T) {
	h := newHarness(t)
	h.runner.Events = &events.Log{}
	h.addLauncher("l-builder00001", "acme/app", launcher.RoleBuilder)
	asked := h.clock.Now().Add(-10 * time.Minute)
	rerun := events.Event{At: asked, Repo: "acme/app", Kind: events.PRFlakyRerun, PR: 11, Detail: events.FlakyRerunDetail(flakyHead, "TestRace")}
	h.facts = RepoFacts{CIFailing: []CIFailure{{PR: 11, Head: flakyHead, Task: "#5"}}, ReviewEvents: []events.Event{rerun}}
	// The first failure, before the re-run was asked for.
	h.runner.Events.Add(events.Event{At: asked.Add(-time.Minute), Repo: "acme/app", Kind: events.CIFailed, PR: 11, Detail: "ci"})
	h.run()
	if made := h.store.made(0); len(made) != 0 {
		t.Fatalf("started %+v while the re-run runs", made)
	}

	h.runner.Events.Add(events.Event{At: asked.Add(5 * time.Minute), Repo: "acme/app", Kind: events.CIFailed, PR: 11, Detail: "ci"})
	h.run()
	made := h.store.made(0)
	if len(made) != 1 || made[0].Rule != string(RuleCIFailing) || made[0].PR != 11 {
		t.Fatalf("after the re-run failed too: starts %+v, want one ci_failing builder for #11", made)
	}
}
