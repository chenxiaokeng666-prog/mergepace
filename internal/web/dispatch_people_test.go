package web

import (
	"fmt"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/mergerule"
)

// personPull is a pull request a person opened on a branch no agent owns.
func personPull(n int, head string, draft bool, headRepo string) string {
	return fmt.Sprintf(`{"number":%d,"state":"open","draft":%t,"created_at":"%s","updated_at":"%s","head":{"ref":"people/x-%d","sha":"%s","repo":{"full_name":"%s"}},"base":{"ref":"main","repo":{"full_name":"acme/app"}},"user":{"login":"alex"}}`,
		n, draft, dts(-48*time.Hour), dts(-time.Hour), n, head, headRepo)
}

// A person's green pull request that its merge rule sends to a reviewer
// agent waits for a review like an agent's (#1553); a draft, a fork or a
// rule that asks for something else starts nothing.
func TestRepoFactsPersonWaitsForReviewer(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	h.set(func() {
		h.pulls = []string{
			personPull(1, "h1", false, "acme/app"), // waits
			personPull(2, "h2", true, "acme/app"),  // draft
			personPull(3, "h3", false, "fork/app"), // fork
			personPull(4, "h4", false, "acme/app"), // rule doesn't ask a reviewer agent
			personPull(5, "h5", false, "acme/app"), // CI not done
			personPull(6, "h6", false, "acme/app"), // a started reviewer already approved it
			personPull(7, "h7", false, "acme/app"), // the head moved after the kept decision
		}
	})
	h.app.keepAnswer(answer(1, "h1", github.ChecksPassing, mergerule.ReviewerAgent, false))
	h.app.keepAnswer(answer(2, "h2", github.ChecksPassing, mergerule.ReviewerAgent, false))
	h.app.keepAnswer(answer(3, "h3", github.ChecksPassing, mergerule.ReviewerAgent, false))
	h.app.keepAnswer(answer(4, "h4", github.ChecksPassing, mergerule.People, false))
	h.app.keepAnswer(answer(5, "h5", github.ChecksPending, mergerule.ReviewerAgent, false))
	h.app.keepAnswer(answer(6, "h6", github.ChecksPassing, mergerule.ReviewerAgent, false))
	h.app.keepAnswer(answer(7, "old", github.ChecksPassing, mergerule.ReviewerAgent, false))
	h.app.Events.Add(events.Event{Repo: "acme/app", Kind: events.Approved, PR: 6, Agent: "octo/reviewer-s-6666aa", Detail: "h6", At: dispatchNow.Add(-10 * time.Minute)})
	h.set(func() { h.extra["/repos/acme/app/issues/6/timeline"] = `[]` })

	f := h.facts(t)
	if len(f.WaitingReview) != 1 || f.WaitingReview[0].PR != 1 || f.WaitingReview[0].Head != "h1" {
		t.Fatalf("waiting review: %+v, want only #1", f.WaitingReview)
	}
	// One start per head: a head a started reviewer approved is held, not
	// started again, and says a person opened it.
	if len(f.StartApproved) != 1 || f.StartApproved[0].PR != 6 || !f.StartApproved[0].AuthorPerson {
		t.Fatalf("start approved: %+v, want #6 by a person", f.StartApproved)
	}
	// Mergepace never merges it: nothing is ready to merge.
	if len(f.ReadyToMerge) != 0 {
		t.Fatalf("ready to merge: %+v", f.ReadyToMerge)
	}
}

// #4044: a person's pull request already approved by a reviewer a launcher
// started names that launcher, so the decider can start the second
// reviewer through another, as for an agent's pull request (#2879).
func TestRepoFactsPersonApprovedThroughLauncher(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	h.set(func() {
		h.pulls = []string{personPull(6, "h6", false, "acme/app")}
		h.extra["/repos/acme/app/issues/6/timeline"] = `[]`
	})
	h.app.keepAnswer(answer(6, "h6", github.ChecksPassing, mergerule.ReviewerAgent, false))
	h.app.Events.Add(events.Event{Repo: "acme/app", Kind: events.Approved, PR: 6, Agent: "octo/reviewer-s-000000a1", Detail: "h6", At: dispatchNow.Add(-10 * time.Minute)})
	h.app.Launch.Store = withLauncherL1(newStartsDB(
		launcher.Start{ID: "s-000000a1", Repo: "acme/app", LauncherID: "l-1", Role: launcher.RoleReviewer},
	))

	f := h.facts(t)
	if len(f.StartApproved) != 1 || f.StartApproved[0].PR != 6 {
		t.Fatalf("start approved: %+v, want #6", f.StartApproved)
	}
	if got := f.ApprovedThrough[6]; len(got) != 1 || got[0] != "l-1" {
		t.Fatalf("approved through: %v, want [l-1]", f.ApprovedThrough)
	}
}

// #4044: people's pull requests have their own cap, so many of them never
// push an older agent pull request past it: its failing CI still gets a fix.
func TestRepoFactsPeopleDontPushAgentPullsPastTheCap(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	h.people = true
	h.set(func() {
		for i := 0; i < dispatchMaxPulls+5; i++ {
			n := 100 + i
			h.pulls = append(h.pulls, personPull(n, fmt.Sprintf("p%d", n), false, "acme/app"))
		}
		h.pulls = append(h.pulls, agentPull(1, "h1", -time.Hour))
		h.bodies[1] = "Closes #11"
	})
	for i := 0; i < dispatchMaxPulls+5; i++ {
		n := 100 + i
		h.app.keepAnswer(answer(n, fmt.Sprintf("p%d", n), github.ChecksPassing, mergerule.ReviewerAgent, false))
	}
	h.app.keepAnswer(answer(1, "h1", github.ChecksFailing, mergerule.ReviewerAgent, false))

	f := h.facts(t)
	if len(f.CIFailing) != 1 || f.CIFailing[0].PR != 1 {
		t.Fatalf("CI failing: %+v, want the older agent pull request #1", f.CIFailing)
	}
	if len(f.WaitingReview) != dispatchMaxPulls {
		t.Fatalf("waiting review: %d people's pull requests, want the cap %d", len(f.WaitingReview), dispatchMaxPulls)
	}
}
