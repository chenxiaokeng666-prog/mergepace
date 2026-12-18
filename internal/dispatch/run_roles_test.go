package dispatch

import (
	"context"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/launcher"
)

// A launcher with several roles is used for each role's starts, and each
// start carries the role it was made for (launch design, "Launchers serve
// several roles").
func TestRunLauncherWithSeveralRoles(t *testing.T) {
	h := newHarness(t)
	l := h.addLauncher("l-team00000001", "acme/app", launcher.RoleBuilder)
	l.Roles = []launcher.Role{launcher.RoleBuilder, launcher.RoleReviewer}
	h.freeTask()
	h.facts.WaitingReview = []PRHead{{PR: 7, Head: "abc1234567890"}}
	h.run()

	made := h.store.made(0)
	roles := map[launcher.Role]int{}
	for _, s := range made {
		if s.LauncherID != "l-team00000001" {
			t.Fatalf("a start went through another launcher: %+v", s)
		}
		roles[s.Role]++
	}
	if roles[launcher.RoleBuilder] != 1 || roles[launcher.RoleReviewer] != 1 {
		t.Fatalf("starts: %+v, want one builder and one reviewer", made)
	}
	for _, c := range h.kind.Calls() {
		var want launcher.Role
		for _, s := range made {
			if s.ID == c.Request.StartID {
				want = s.Role
			}
		}
		if c.Request.Role != want {
			t.Fatalf("request %s has role %s, its start %s", c.Request.StartID, c.Request.Role, want)
		}
	}
	h.checkLogs()
}

// A launcher saved with one role (every launcher from before roles) is
// used only for that role, as before.
func TestRunOneRoleLauncherUnchanged(t *testing.T) {
	h := newHarness(t)
	h.addLauncher("l-builder00001", "acme/app", launcher.RoleBuilder)
	h.facts = RepoFacts{WaitingReview: []PRHead{{PR: 7, Head: "abc1234567890"}}}
	h.run()
	if made := h.store.made(0); len(made) != 0 {
		t.Fatalf("a builder launcher started a reviewer: %+v", made)
	}

	h = newHarness(t)
	h.addLauncher("l-reviewer0001", "acme/app", launcher.RoleReviewer)
	h.freeTask()
	h.run()
	if made := h.store.made(0); len(made) != 0 {
		t.Fatalf("a reviewer launcher started a builder: %+v", made)
	}
}

// A launcher with several roles counts as usable for each role it serves,
// and only for those.
func TestPoolCountsEachRole(t *testing.T) {
	h := newHarness(t)
	l := h.addLauncher("l-team00000001", "acme/app", launcher.RoleReviewer)
	l.Roles = []launcher.Role{launcher.RoleReviewer, launcher.RoleBuilder}
	h.addLauncher("l-reviewer0001", "acme/app", launcher.RoleReviewer)
	now := h.clock.Now()
	p := h.runner.newPool("acme/app", h.store.launchers, nil, now)
	if u := p.usable(now); u[RoleBuilder] != 1 || u[RoleReviewer] != 2 || len(u) != 2 {
		t.Fatalf("usable: %v", u)
	}
	if tiers := p.usableTiers(now); tiers[RoleBuilder][TierStandard] != 1 || tiers[RoleReviewer][TierStandard] != 2 {
		t.Fatalf("usable tiers: %v", tiers)
	}
	if !p.slots[0].ok(launcher.RoleBuilder, now) || p.slots[1].ok(launcher.RoleBuilder, now) {
		t.Fatal("ok doesn't follow the roles each launcher serves")
	}
	if p.slots[0].ok("planner", now) {
		t.Fatal("a role the dispatcher doesn't start counts as usable")
	}
}

// A launcher whose reviewer runs sign in as the builders' account starts
// no reviewer: their approvals can't count (#1901). Its builders go on,
// another reviewer launcher still starts reviewers, and the hold names
// the launcher and why.
func TestRunReviewersCantApproveHeld(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	l := h.addLauncher("l-team00000001", "acme/app", launcher.RoleBuilder)
	l.Roles = []launcher.Role{launcher.RoleBuilder, launcher.RoleReviewer}
	var asked int
	h.runner.ReviewersCantApprove = func(_ context.Context, repo string, ls []launcher.Launcher, _ []launcher.Start) map[string]CantApprove {
		asked++
		if repo != "acme/app" || len(ls) != 1 {
			t.Errorf("asked about %s with %d launchers", repo, len(ls))
		}
		return map[string]CantApprove{"l-team00000001": CantApproveSameAccount}
	}
	h.freeTask()
	h.facts.WaitingReview = []PRHead{{PR: 7, Head: "abc1234567890"}}
	h.run()
	made := h.store.made(0)
	if asked != 1 || len(made) != 1 || made[0].Role != launcher.RoleBuilder {
		t.Fatalf("asked %d times, starts %+v: want one builder", asked, made)
	}
	var why string
	for _, r := range h.runner.Held("acme/app") {
		if r.Role == RoleReviewer {
			why = r.Why
		}
	}
	if !strings.Contains(why, "Reviewer is "+SameAccountNoRunsAsWhy) {
		t.Fatalf("the reviewer's hold says %q", why)
	}

	// A second launcher that isn't held starts the reviewer.
	h = newHarness(t)
	h.addLauncher("l-reviewer000a", "acme/app", launcher.RoleReviewer)
	h.addLauncher("l-reviewer000b", "acme/app", launcher.RoleReviewer)
	h.runner.ReviewersCantApprove = func(context.Context, string, []launcher.Launcher, []launcher.Start) map[string]CantApprove {
		return map[string]CantApprove{"l-reviewer000a": CantApproveSameAccount}
	}
	h.facts.WaitingReview = []PRHead{{PR: 7, Head: "abc1234567890"}}
	h.run()
	if made := h.store.made(0); len(made) != 1 || made[0].LauncherID != "l-reviewer000b" {
		t.Fatalf("starts %+v: want one reviewer through the other launcher", made)
	}
}

// TryBroken is asked once per run with the launchers, even when none is
// usable (all broken), and not while starts are paused (#2448).
func TestRunTriesBrokenLaunchers(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	l := h.addLauncher("l-reviewer000a", "acme/app", launcher.RoleReviewer)
	l.Broken = launcher.BrokenReason
	var asked int
	h.runner.TryBroken = func(_ context.Context, repo string, ls []launcher.Launcher, _ []launcher.Start) {
		asked++
		if repo != "acme/app" || len(ls) != 1 || ls[0].Broken == "" {
			t.Errorf("asked about %s with launchers %+v", repo, ls)
		}
	}
	paused := true
	h.runner.Hold = func(string) (string, HoldCode) {
		if paused {
			return "Starting agents is paused for acme/app.", HoldPaused
		}
		return "", ""
	}
	h.run()
	if asked != 0 {
		t.Fatalf("asked %d times while paused, want 0", asked)
	}
	paused = false
	h.run()
	if asked != 1 {
		t.Fatalf("asked %d times, want 1", asked)
	}
}
