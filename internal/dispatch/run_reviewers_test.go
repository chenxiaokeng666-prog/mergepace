package dispatch

import (
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/launcher"
)

// #2879: a head a reviewer run of one launcher approved, which waits for
// another reviewer agent, is started through the other reviewer launcher,
// found by its old start for the head whatever its age; with only the
// launcher that approved, nothing is started.
func TestRunSecondReviewerThroughAnotherLauncher(t *testing.T) {
	const head = "abc1230000000000000000000000000000000000"
	setup := func(two bool) (*harness, int) {
		h := newHarness(t)
		h.addLauncher("l-x0000000001", "acme/app", launcher.RoleReviewer)
		if two {
			h.addLauncher("l-y0000000001", "acme/app", launcher.RoleReviewer)
		}
		// The run of l-x that approved, long ago (past BudgetWindow): only
		// its head finds it.
		h.store.mu.Lock()
		at := h.clock.Now().Add(-30 * time.Hour)
		h.store.starts = append(h.store.starts, launcher.Start{ID: "s-00000000a1", Repo: "acme/app", LauncherID: "l-x0000000001", Role: launcher.RoleReviewer,
			Rule: string(RuleReview), PR: 9, Head: head, At: at, CalledIn: at.Add(time.Minute), Ended: at.Add(time.Hour), Result: launcher.ResultSent})
		n := len(h.store.starts)
		h.store.mu.Unlock()
		h.facts.StartApproved = []PRHead{{PR: 9, Head: head}}
		h.facts.ApprovedThrough = map[int][]string{9: {"l-x0000000001"}}
		h.facts.ReviewEvents = []events.Event{{Kind: events.Approved, PR: 9, Detail: head, Agent: "octo/reviewer-s-00000000a1", At: at.Add(30 * time.Minute)}}
		return h, n
	}
	h, n := setup(true)
	h.run()
	if made := h.store.made(n); len(made) != 1 || made[0].LauncherID != "l-y0000000001" || made[0].Role != launcher.RoleReviewer || made[0].PR != 9 || made[0].Head != head {
		t.Fatalf("second reviewer: %+v", made)
	}
	// The next run doesn't start l-x, nor l-y again.
	h.clock.Add(3 * HandoutIdle)
	h.run()
	if made := h.store.made(n); len(made) != 1 {
		t.Fatalf("started again: %+v", made)
	}

	h, n = setup(false)
	h.run()
	if made := h.store.made(n); len(made) != 0 {
		t.Fatalf("only the launcher that approved: %+v", made)
	}
}

// pickFor takes the launcher a request names while it is usable for the
// role, and nothing else; without a name it picks as before.
func TestPickFor(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 19, 9, 0, 0, 0, time.UTC)
	kind := &launcher.Fake{}
	mk := func(id, tier string, role launcher.Role) *slot {
		return &slot{l: launcher.Launcher{ID: id, Repo: "acme/app", Kind: "fake", Role: role, Tier: tier}, kind: kind}
	}
	p := &pool{slots: []*slot{mk("l-a", "", launcher.RoleReviewer), mk("l-b", "strong", launcher.RoleReviewer), mk("l-c", "", launcher.RoleBuilder)}}
	if refs := p.usableRefs(launcher.RoleReviewer, now); len(refs) != 2 || refs[0] != (LauncherRef{ID: "l-a", Tier: TierStandard}) || refs[1] != (LauncherRef{ID: "l-b", Tier: TierStrong}) {
		t.Fatalf("usable reviewers: %+v", refs)
	}
	if s, ok := p.pickFor(StartRequest{Role: RoleReviewer, Launcher: "l-b", LauncherTier: TierStrong}, now); !ok || s.l.ID != "l-b" || s.hour != 1 {
		t.Fatalf("named: %+v %v", s, ok)
	}
	if _, ok := p.pickFor(StartRequest{Role: RoleReviewer, Launcher: "l-c"}, now); ok {
		t.Fatal("a builder launcher was picked for a reviewer")
	}
	if _, ok := p.pickFor(StartRequest{Role: RoleReviewer, Launcher: "l-gone"}, now); ok {
		t.Fatal("a launcher that isn't there was picked")
	}
	p.slots[0].l.Paused = true
	if _, ok := p.pickFor(StartRequest{Role: RoleReviewer, Launcher: "l-a"}, now); ok {
		t.Fatal("a paused launcher was picked")
	}
	if s, ok := p.pickFor(StartRequest{Role: RoleReviewer, LauncherTier: TierStandard}, now); !ok || s.l.ID != "l-b" {
		t.Fatalf("by tier: %+v %v", s, ok)
	}
	// decideStarts keeps each start's launcher; prHeads names approved heads.
	if got := decideStarts([]launcher.Start{{ID: "s-1", LauncherID: "l-a", Role: launcher.RoleReviewer}}, nil); len(got) != 1 || got[0].Launcher != "l-a" {
		t.Fatalf("decideStarts: %+v", got)
	}
	if heads := prHeads(RepoFacts{StartApproved: []PRHead{{PR: 9, Head: "abc"}}}); len(heads) != 1 || heads[0] != "abc" {
		t.Fatalf("prHeads: %v", heads)
	}
}
