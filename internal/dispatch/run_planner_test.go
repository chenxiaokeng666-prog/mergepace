package dispatch

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/launcher"
)

func TestPoolDownOnceNamesABothRolesLauncherOnce(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 13, 11, 0, 0, 0, time.UTC)
	p := &pool{slots: []*slot{
		{l: launcher.Launcher{Role: launcher.RoleBuilder, Roles: []launcher.Role{launcher.RoleBuilder, launcher.RoleReviewer}, Paused: true}},
		{l: launcher.Launcher{Role: launcher.RoleReviewer, Broken: "secret-token-in-an-error"}},
	}}
	got := strings.Join(p.downOnce(now), "; ")
	want := "Connection (builders and reviewers) is paused; Reviewer is broken"
	if got != want {
		t.Fatalf("downOnce:\n got %q\nwant %q", got, want)
	}
}

func TestSlotWhySaysWaitingForAWorker(t *testing.T) {
	t.Parallel()
	s := &slot{l: launcher.Launcher{Role: launcher.RoleBuilder}, kind: &launcher.Fake{KindName: "x"}}
	if got := s.why(launcher.RoleBuilder, time.Now()); got != "waiting for a worker to connect" {
		t.Fatalf("why: %q", got)
	}
}

// Rule 3b through the runner: a planner start goes to a launcher serving
// planner, is recorded with the issue's ref, and a later run (a restart
// reads the same records) doesn't repeat it.
func TestRunStartsPlannerForQuestion(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	l := h.addLauncher("l-plan00000001", "acme/app", launcher.RoleBuilder)
	l.Roles = []launcher.Role{launcher.RoleBuilder, launcher.RolePlanner}
	h.facts = RepoFacts{PlannerLevel: "questions", Questions: []PlannerQuestion{{Ref: "#7", At: h.clock.Now().Add(-time.Hour)}}}
	h.run()
	made := h.store.made(0)
	if len(made) != 1 || made[0].Role != launcher.RolePlanner || made[0].Rule != string(RulePlanner) || made[0].Task != "#7" || made[0].PR != 0 {
		t.Fatalf("starts = %+v, want one planner start for #7", made)
	}
	if calls := h.kind.Calls(); len(calls) != 1 || calls[0].Request.Role != launcher.RolePlanner || calls[0].Request.Task != "#7" {
		t.Fatalf("requests = %+v", calls)
	}
	h.clock.Add(time.Hour)
	h.run()
	if made := h.store.made(0); len(made) != 1 {
		t.Fatalf("a second run started again: %+v", made)
	}
	h.checkLogs()
}

// A question that waited 2 days still gets its planner (#2466), once.
func TestRunStartsPlannerForOldQuestion(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	l := h.addLauncher("l-plan00000002", "acme/app", launcher.RoleBuilder)
	l.Roles = []launcher.Role{launcher.RoleBuilder, launcher.RolePlanner}
	h.facts = RepoFacts{PlannerLevel: "questions", Questions: []PlannerQuestion{{Ref: "#7", At: h.clock.Now().Add(-48 * time.Hour)}}}
	h.run()
	if made := h.store.made(0); len(made) != 1 || made[0].Task != "#7" || made[0].Head != "#7" {
		t.Fatalf("starts = %+v, want one planner start for #7", made)
	}
	h.clock.Add(time.Hour)
	h.run()
	if made := h.store.made(0); len(made) != 1 {
		t.Fatalf("a second run started again: %+v", made)
	}
}

// The per-issue limit counts planner starts whatever their age: two starts
// made more than a day ago (found by the issue's ref, not among the recent
// starts) still stop a third.
func TestRunPlannerLimitCountsOldStarts(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	l := h.addLauncher("l-plan00000002", "acme/app", launcher.RoleBuilder)
	l.Roles = []launcher.Role{launcher.RoleBuilder, launcher.RolePlanner}
	now := h.clock.Now()
	for i, age := range []time.Duration{72 * time.Hour, 50 * time.Hour} {
		h.store.mu.Lock()
		h.store.starts = append(h.store.starts, launcher.Start{
			ID: fmt.Sprintf("s-old000000%d", i), Repo: "acme/app", LauncherID: l.ID, Role: launcher.RolePlanner,
			Rule: string(RulePlanner), Task: "#7", Head: "#7", At: now.Add(-age), Result: launcher.ResultSent, Ended: now.Add(-age + time.Minute),
		})
		h.store.mu.Unlock()
	}
	h.facts = RepoFacts{PlannerLevel: "questions", Questions: []PlannerQuestion{{Ref: "#7", At: now.Add(-time.Minute)}}}
	h.run()
	if made := h.store.made(2); len(made) != 0 {
		t.Fatalf("a third planner start for #7: %+v", made)
	}
}

// A launcher that doesn't serve planner starts none, and the hold says what
// to do; with the planner off it says nothing.
func TestRunPlannerHeldWithoutPlannerLauncher(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.addLauncher("l-build0000001", "acme/app", launcher.RoleBuilder)
	h.facts = RepoFacts{PlannerLevel: "questions", Questions: []PlannerQuestion{{Ref: "#7", At: h.clock.Now().Add(-time.Hour)}}}
	h.run()
	if made := h.store.made(0); len(made) != 0 {
		t.Fatalf("starts = %+v", made)
	}
	var said bool
	for _, r := range h.runner.Held("acme/app") {
		said = said || strings.Contains(r.Why, NoPlannerWhy)
	}
	if !said {
		t.Fatalf("held = %+v, want %q", h.runner.Held("acme/app"), NoPlannerWhy)
	}
}

// Rule 7a through the runner: an improver start goes to a launcher serving
// improver, and a later run (a restart reads the same records) doesn't
// repeat it before its period has passed, though the facts still show the
// merge it was started for.
func TestRunStartsImprover(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	l := h.addLauncher("l-impr00000001", "acme/app", launcher.RoleBuilder)
	l.Roles = []launcher.Role{launcher.RoleImprover}
	h.facts = RepoFacts{ImproverLevel: "every_6h", ImproverMergedAt: h.clock.Now().Add(-time.Hour)}
	h.run()
	made := h.store.made(0)
	if len(made) != 1 || made[0].Role != launcher.RoleImprover || made[0].Rule != string(RuleImprover) {
		t.Fatalf("starts = %+v, want one improver start", made)
	}
	if calls := h.kind.Calls(); len(calls) != 1 || calls[0].Request.Role != launcher.RoleImprover {
		t.Fatalf("requests = %+v", calls)
	}
	h.clock.Add(time.Hour)
	h.run()
	if made := h.store.made(0); len(made) != 1 {
		t.Fatalf("a second run started again: %+v", made)
	}
	h.checkLogs()
}
