package dispatch

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/launcher"
)

// #373: reviewer and merger starts are found by head, whatever their age:
// a day-old start for a head that is still the pull request's newest isn't
// sent again.
func TestRunFindsOldStartsByHead(t *testing.T) {
	h := newHarness(t)
	h.addLauncher("l-reviewer000a", "acme/app", launcher.RoleReviewer)
	h.addLauncher("l-builder0000a", "acme/app", launcher.RoleBuilder)
	old := h.clock.Now().Add(-3 * BudgetWindow)
	recent := h.clock.Now().Add(-20 * time.Minute)
	h.store.starts = append(h.store.starts,
		launcher.Start{ID: "s-00000000r1", Repo: "acme/app", LauncherID: "l-reviewer000a", Role: launcher.RoleReviewer,
			Rule: string(RuleReview), PR: 7, Head: "abc123", At: recent, CalledIn: recent.Add(time.Minute), Result: launcher.ResultSent},
		launcher.Start{ID: "s-00000000m1", Repo: "acme/app", LauncherID: "l-builder0000a", Role: launcher.RoleBuilder,
			Rule: string(RuleMerge), PR: 8, Head: "def456", At: old, CalledIn: old.Add(time.Minute), ClaimGranted: true, Result: launcher.ResultSent})
	h.facts = RepoFacts{WaitingReview: []PRHead{{PR: 7, Head: "abc123"}}, ReadyToMerge: []PRHead{{PR: 8, Head: "def456"}}}
	h.run()
	if made := h.store.made(2); len(made) != 0 {
		t.Fatalf("started again for heads that already had a start: %+v", made)
	}
	if len(h.store.headCalls) != 1 || strings.Join(h.store.headCalls[0], ",") != "abc123,def456" {
		t.Fatalf("heads looked up: %v", h.store.headCalls)
	}
	// A new head is started.
	h.facts.WaitingReview[0].Head = "abc999"
	h.run()
	if made := h.store.made(2); len(made) != 1 || made[0].Head != "abc999" {
		t.Fatalf("new head: %+v", made)
	}
}

// A CI-failing builder is tried CIFailingTries times per commit whatever its age: the head of a
// failing pull request is looked up too, so a start older than
// BudgetWindow isn't sent again; a new failing head is.
func TestRunFindsOldCIFailingStartsByHead(t *testing.T) {
	h := newHarness(t)
	h.addLauncher("l-builder0000a", "acme/app", launcher.RoleBuilder)
	old := h.clock.Now().Add(-3 * BudgetWindow)
	h.store.starts = append(h.store.starts,
		launcher.Start{ID: "s-00000000c1", Repo: "acme/app", LauncherID: "l-builder0000a", Role: launcher.RoleBuilder,
			Rule: string(RuleCIFailing), PR: 9, Head: "fff111", Task: "#5", At: old, CalledIn: old.Add(time.Minute), ClaimGranted: true, Result: launcher.ResultSent},
		launcher.Start{ID: "s-00000000c2", Repo: "acme/app", LauncherID: "l-builder0000a", Role: launcher.RoleBuilder,
			Rule: string(RuleCIFailing), PR: 9, Head: "fff111", Task: "#5", At: old.Add(time.Hour), CalledIn: old.Add(time.Hour + time.Minute), ClaimGranted: true, Result: launcher.ResultSent})
	h.facts = RepoFacts{CIFailing: []CIFailure{{PR: 9, Head: "fff111", Task: "#5"}}}
	h.run()
	if made := h.store.made(2); len(made) != 0 {
		t.Fatalf("started again for a failing head that already had a builder: %+v", made)
	}
	if len(h.store.headCalls) != 1 || strings.Join(h.store.headCalls[0], ",") != "fff111" {
		t.Fatalf("heads looked up: %v", h.store.headCalls)
	}
	h.facts.CIFailing[0].Head = "fff222"
	h.run()
	if made := h.store.made(2); len(made) != 1 || made[0].Head != "fff222" || made[0].Rule != string(RuleCIFailing) {
		t.Fatalf("new failing head: %+v", made)
	}
}

// #1054, the #913 case: a red head got one builder, which was refused its
// claim because another pull request held the files (it commented and
// stopped). The blocker merged, the files are free, and the head is still
// red: one more builder starts, once, and then no more for that head.
func TestRunRetriesRedHeadWhenTheClashClears(t *testing.T) {
	h := newHarness(t)
	h.addLauncher("l-builder0000a", "acme/app", launcher.RoleBuilder)
	at := h.clock.Now().Add(-4 * time.Hour)
	h.store.starts = append(h.store.starts,
		launcher.Start{ID: "s-00000000d1", Repo: "acme/app", LauncherID: "l-builder0000a", Role: launcher.RoleBuilder,
			Rule: string(RuleCIFailing), PR: 913, Head: "aaa913", Task: "#906", At: at, CalledIn: at.Add(time.Minute), Result: launcher.ResultSent})
	h.facts = RepoFacts{CIFailing: []CIFailure{{PR: 913, Head: "aaa913", Task: "#906"}}}
	h.run()
	made := h.store.made(1)
	if len(made) != 1 || made[0].PR != 913 || made[0].Rule != string(RuleCIFailing) {
		t.Fatalf("red head after a refused start: %+v, want one more builder for #913", made)
	}
	// That one stops too: the head has had its two tries.
	h.run()
	if made := h.store.made(1); len(made) != 1 {
		t.Fatalf("started a third builder for the same head: %+v", made)
	}
}

// #2379: one free task and a builder started for it that hasn't taken it
// yet: a merge in between starts no second builder for the same task.
func TestRunStartsOneBuilderPerFreeTask(t *testing.T) {
	h := newHarness(t)
	h.addLauncher("l-builder00001", "acme/app", launcher.RoleBuilder)
	h.kind.answer("l-builder00001", launcher.Outcome{Result: launcher.ResultSent, RunID: "run-1", Detail: "Started."})
	h.freeTask()
	h.facts.FreeTasks = 1
	h.run()
	if made := h.store.made(0); len(made) != 1 {
		t.Fatalf("first run: %d starts, want 1", len(made))
	}
	h.clock.Add(2 * time.Minute)
	h.facts.LastMerge = h.clock.Now() // a merge since: rule 7 would allow one more
	h.run()
	if made := h.store.made(1); len(made) != 0 {
		t.Fatalf("a second builder for the one free task: %+v", made)
	}
	h.facts.FreeTasks = 2 // another task came free
	h.run()
	if made := h.store.made(1); len(made) != 1 {
		t.Fatalf("a second free task: %d starts, want 1", len(made))
	}
}

// #4089: each start is saved with the tier of the work it was made for,
// and a later run (a restart reads the same records) counts a builder still
// waiting for its task only against free tasks of that tier: a light one on
// its way doesn't hold off a builder for a free strong task.
func TestRunSavesTheStartTier(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	l := h.addLauncher("l-builder00001", "acme/app", launcher.RoleBuilder)
	l.Tier = "strong"
	h.kind.answer("l-builder00001", launcher.Outcome{Result: launcher.ResultSent, RunID: "run-1", Detail: "Started."})
	h.freeTask()
	h.facts.FreeTasks = 2
	h.facts.FreeTiers = map[Tier]int{TierLight: 1, TierStrong: 1}
	h.facts.FreeTaskTier = TierLight
	h.run()
	made := h.store.made(0)
	if len(made) != 1 || made[0].WorkTier != string(TierLight) {
		t.Fatalf("first run: %+v, want one builder saved with work tier light", made)
	}
	h.clock.Add(2 * time.Minute)
	h.facts.LastMerge = h.clock.Now()
	h.facts.FreeTaskTier = TierStrong
	h.run()
	made = h.store.made(1)
	if len(made) != 1 || made[0].WorkTier != string(TierStrong) {
		t.Fatalf("a free strong task with a light builder on its way: %+v, want one strong builder", made)
	}
}

// #3481, the #3450 case: two builders for a review were refused their
// claim for a file #50 held. Recorded with their starts (as after a
// restart), they aren't counted: none starts while #50 is open, and the
// first run after it merged starts one. The open pull requests are read
// only when a refused start needs them.
func TestRunChangesRefusedStartsWaitForTheHolder(t *testing.T) {
	h := newHarness(t)
	h.addLauncher("l-builder0000a", "acme/app", launcher.RoleBuilder)
	open := map[int]bool{9: true, 50: true}
	reads := 0
	h.runner.OpenPRs = func(_ context.Context, repo string) (map[int]bool, error) {
		reads++
		if repo != "acme/app" {
			t.Errorf("open pull requests read for %q", repo)
		}
		return open, nil
	}
	h.facts = RepoFacts{ChangesRequested: []ChangeRequest{{PR: 9, ReviewID: "r1", Task: "#3", Writer: true}}}
	h.run()
	if made := h.store.made(0); len(made) != 1 || reads != 0 {
		t.Fatalf("no refused starts: made %+v, open pull requests read %d times; want one builder, no read", made, reads)
	}
	h.store.mu.Lock()
	h.store.starts = nil
	for i, id := range []string{"s-00000000f1", "s-00000000f2"} {
		at := h.clock.Now().Add(-time.Duration(60-10*i) * time.Minute)
		h.store.starts = append(h.store.starts, launcher.Start{ID: id, Repo: "acme/app", LauncherID: "l-builder0000a", Role: launcher.RoleBuilder,
			Rule: string(RuleChanges), PR: 9, ReviewID: "r1", Task: "#3", At: at, CalledIn: at.Add(time.Minute), Ended: at.Add(2 * time.Minute),
			Result: launcher.ResultSent, HeldBy: 50, HeldFile: "docs/merge-rules.md"})
	}
	h.store.mu.Unlock()
	h.run()
	if made := h.store.made(2); len(made) != 0 || reads != 1 {
		t.Fatalf("#50 open: made %+v, read %d; want none, one read", made, reads)
	}
	delete(open, 50) // #50 merged
	h.run()
	if made := h.store.made(2); len(made) != 1 || made[0].PR != 9 || made[0].Rule != string(RuleChanges) || made[0].ReviewID != "r1" {
		t.Fatalf("#50 merged: made %+v, want one builder for #9's review", made)
	}
}

// decideStarts carries why a start's claim was refused (#3481).
func TestDecideStartsCarriesTheRefusal(t *testing.T) {
	t.Parallel()
	got := decideStarts([]launcher.Start{{ID: "s-a", Role: launcher.RoleBuilder, Rule: string(RuleChanges), HeldBy: 50, HeldFile: "a.go", Result: launcher.ResultSent},
		{ID: "s-b", Role: launcher.RoleBuilder, Rule: string(RuleChanges), HeldMain: true, Result: launcher.ResultSent}}, nil)
	if len(got) != 2 || got[0].HeldBy != 50 || got[0].HeldFile != "a.go" || got[0].HeldMain || !got[1].HeldMain || got[1].HeldBy != 0 {
		t.Fatalf("decideStarts: %+v", got)
	}
}

// A launcher whose adder lost write access starts nothing, in any role
// (#5313): another launcher still starts, the hold names why in the
// hook's own words, the stopped launcher gets no trial start, and the
// hook is asked once per run with the run's launchers.
func TestRunAddersGoneStartsNothing(t *testing.T) {
	t.Parallel()
	const why = "stopped: octo, who added it, no longer has write access to acme/app"
	h := newHarness(t)
	gone := h.addLauncher("l-gone00000001", "acme/app", launcher.RoleBuilder)
	gone.Roles = []launcher.Role{launcher.RoleBuilder, launcher.RoleReviewer}
	h.addLauncher("l-ok0000000001", "acme/app", launcher.RoleBuilder)
	var asked int
	h.runner.AddersGone = func(_ context.Context, repo string, ls []launcher.Launcher) map[string]string {
		asked++
		if repo != "acme/app" || len(ls) != 2 {
			t.Errorf("asked about %s with %d launchers", repo, len(ls))
		}
		return map[string]string{"l-gone00000001": why}
	}
	h.freeTask()
	h.run()
	if made := h.store.made(0); asked != 1 || len(made) != 1 || made[0].LauncherID != "l-ok0000000001" {
		t.Fatalf("asked %d times, starts %+v: want one, through the other launcher", asked, made)
	}

	// Alone, it starts nothing and the hold says why; a broken one whose
	// adder is gone gets no trial start either.
	h = newHarness(t)
	l := h.addLauncher("l-gone00000001", "acme/app", launcher.RoleBuilder)
	l.Roles = []launcher.Role{launcher.RoleBuilder, launcher.RoleReviewer}
	h.addLauncher("l-broken000001", "acme/app", launcher.RoleBuilder).Broken = launcher.BrokenReason
	h.runner.AddersGone = func(context.Context, string, []launcher.Launcher) map[string]string {
		return map[string]string{"l-gone00000001": why, "l-broken000001": why}
	}
	h.runner.TryBroken = func(_ context.Context, _ string, ls []launcher.Launcher, _ []launcher.Start) {
		if len(ls) != 0 {
			t.Errorf("a trial was offered launchers whose adder is gone: %+v", ls)
		}
	}
	h.freeTask()
	h.facts.WaitingReview = []PRHead{{PR: 7, Head: "abc1234567890"}}
	h.run()
	if made := h.store.made(0); len(made) != 0 {
		t.Fatalf("starts %+v: want none", made)
	}
	held := h.runner.Held("acme/app")
	if len(held) != 1 || held[0].Code != HoldNoLauncher || !strings.Contains(held[0].Why, "Connection (builders and reviewers) is "+why) || !strings.Contains(held[0].Why, "Builder is "+why) {
		t.Fatalf("held: %+v", held)
	}

	// Once the hook names it no more (access given back), it starts again.
	h.runner.AddersGone = func(context.Context, string, []launcher.Launcher) map[string]string { return nil }
	h.runner.TryBroken = nil
	h.clock.Add(time.Minute)
	h.run()
	if made := h.store.made(0); len(made) == 0 || made[0].LauncherID != "l-gone00000001" {
		t.Fatalf("starts %+v after access came back: want the launcher", made)
	}
}
