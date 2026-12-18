package dispatch

import (
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/launcher"
)

func TestRunNeverStartsOnAWeakerTier(t *testing.T) {
	h := newHarness(t)
	h.addLauncher("l-light0000001", "acme/app", launcher.RoleBuilder).Tier = "light"
	h.addLauncher("l-strong000001", "acme/app", launcher.RoleBuilder).Tier = "strong"
	// The light one was started longest ago, so it would be picked first
	// without tiers.
	h.addStart("s-00000000s1", "l-strong000001", launcher.RoleBuilder, 10*time.Minute, launcher.ResultSent)
	h.freeTask()
	h.run()
	if made := h.store.made(1); len(made) != 1 || made[0].LauncherID != "l-strong000001" {
		t.Fatalf("a standard task was not started on the strong launcher: %+v", made)
	}
}

func TestRunHoldsWhenOnlyAWeakerTierWorks(t *testing.T) {
	h := newHarness(t)
	h.addLauncher("l-light0000001", "acme/app", launcher.RoleBuilder).Tier = "light"
	h.freeTask()
	h.facts.FreeTaskTier = TierStrong
	h.run()
	if made := h.store.made(0); len(made) != 0 {
		t.Fatalf("a strong task was started on a light launcher: %+v", made)
	}
	// A strong launcher is then used, and told the work's tier.
	h.addLauncher("l-strong000001", "acme/app", launcher.RoleBuilder).Tier = "strong"
	h.run()
	calls := h.kind.Calls()
	if len(calls) != 1 || calls[0].Launcher.ID != "l-strong000001" || calls[0].Request.Tier != "strong" {
		t.Fatalf("calls: %+v", calls)
	}
	if !strings.Contains(h.logs.String(), "needs a strong agent") {
		t.Fatalf("no reason logged:\n%s", h.logs.String())
	}
}

func TestRunLightTaskPrefersALightLauncher(t *testing.T) {
	h := newHarness(t)
	h.addLauncher("l-standard0001", "acme/app", launcher.RoleBuilder)
	h.addLauncher("l-light0000001", "acme/app", launcher.RoleBuilder).Tier = "light"
	h.addStart("s-00000000l1", "l-light0000001", launcher.RoleBuilder, 10*time.Minute, launcher.ResultSent)
	h.freeTask()
	h.facts.FreeTaskTier = TierLight
	h.run()
	if made := h.store.made(1); len(made) != 1 || made[0].LauncherID != "l-light0000001" {
		t.Fatalf("a light task was not started on the light launcher: %+v", made)
	}
}

func TestLauncherTierIsValidated(t *testing.T) {
	for tier, ok := range map[string]bool{"": true, "light": true, "standard": true, "strong": true, "huge": false, "Strong": false} {
		if launcher.ValidTier(tier) != ok {
			t.Errorf("ValidTier(%q) = %v", tier, !ok)
		}
	}
}

// availKind is a kind that can start only while something waits.
type availKind struct {
	*launcher.Fake
	open bool
}

func (k *availKind) Available(string, launcher.Role, string) bool { return k.open }

// A worker launcher counts only while a worker serving it waits (#469).
func TestRunWorkerLauncherOnlyWhileWaiting(t *testing.T) {
	h := newHarness(t)
	k := &availKind{Fake: &launcher.Fake{KindName: "waiting"}}
	h.runner.Kinds.(*launcher.Registry).Register(k)
	l := h.addLauncher("l-worker000001", "acme/app", launcher.RoleBuilder)
	l.Kind = "waiting"
	h.freeTask()
	h.run()
	if made := h.store.made(0); len(made) != 0 {
		t.Fatalf("started with nobody waiting: %+v", made)
	}
	k.open = true
	h.clock.Add(time.Minute)
	h.run()
	if made := h.store.made(0); len(made) != 1 {
		t.Fatalf("not started while a worker waits: %+v", made)
	}
}

// A worker start nobody confirmed doesn't hold the worker launcher back
// (#488 review): the next run may start again at once.
func TestRunFailedWorkerStartDoesntHoldBack(t *testing.T) {
	h := newHarness(t)
	k := &availKind{Fake: &launcher.Fake{KindName: "waiting"}, open: true}
	k.SetOutcome(launcher.Outcome{Result: launcher.ResultFailed, Detail: "nobody confirmed"}, nil)
	h.runner.Kinds.(*launcher.Registry).Register(k)
	h.addLauncher("l-worker000001", "acme/app", launcher.RoleBuilder).Kind = "waiting"
	h.freeTask()
	h.run()
	h.clock.Add(time.Minute)
	h.run()
	if n := len(k.Calls()); n != 2 {
		t.Fatalf("%d starts, want 2 (a failed worker start doesn't hold the launcher back)", n)
	}
}
