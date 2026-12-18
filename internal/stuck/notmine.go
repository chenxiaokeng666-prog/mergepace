package stuck

// Pull requests whose failed CI isn't their own (#6258, part 3 of #6184): no
// builder is started for them (route.NotMine, #6201), so Stuck says why they
// sit, from the dispatcher's hold: saved facts only, nothing new is read.

import (
	"fmt"
	"strings"
	"time"
)

// CINotItsOwn is the kind of an item for a pull request whose every failed
// test isn't its own fault: see NotMineFailure.
const CINotItsOwn = "ci_not_its_own"

// The reasons a failure isn't the pull request's own (NotMineFailure.Reason).
// The caller maps route.NotMineReason to them.
const (
	NotMineMain       = "main"       // every failed test fails on main
	NotMineShared     = "shared"     // they fail on other open pull requests too
	NotMineFlaky      = "flaky"      // they are on the known-flaky list
	NotMineUnfinished = "unfinished" // CI was cancelled, lost its runner or never started
)

// NotMineFailure is one pull request whose failed CI isn't its own. The
// caller lists it only when every failure is marked so (route.NotMine
// answers nothing otherwise: the failure stays the pull request's own).
type NotMineFailure struct {
	PR     int
	Reason string // one of the NotMine… constants; any other is left out
	// Why is the reason in the dispatcher's words ("Known flaky test:
	// re-run"); it opens the item's line.
	Why   string
	Since time.Time
}

// notMineFix is the one next action for a reason; "" for an unknown one.
func notMineFix(reason, pr, host string, rerunOn bool) string {
	switch reason {
	case NotMineMain:
		return waitsForMainFix(pr)
	case NotMineShared:
		return "Nothing to do for " + pr + ": once the shared cause is fixed, a builder is started for " + pr + " if its tests still fail."
	case NotMineFlaky:
		return "Re-run the failed checks on " + pr + "'s Checks tab: these tests are known to fail now and then, so no builder is started for it."
	case NotMineUnfinished:
		return stoppedFix(host, false, rerunOn)
	}
	return ""
}

// notMineSet is the pull requests (numbers) with a listed NotMineFailure.
func notMineSet(f Facts) map[int]bool {
	set := map[int]bool{}
	for _, n := range f.NotMine {
		if notMineFix(n.Reason, "", "", false) != "" {
			set[n.PR] = true
		}
	}
	return set
}

// notMineItems makes a ci_not_its_own item for each of f.NotMine, oldest
// first as given, none for a pull request that already has an item (its own
// line says it) or for a reason it doesn't know (fail closed: nothing is
// said that isn't known).
func notMineItems(f Facts, have map[string]bool) []Item {
	var out []Item
	for _, n := range f.NotMine {
		ref := fmt.Sprintf("PR #%d", n.PR)
		if n.Since.IsZero() || have[ref] {
			continue
		}
		fix := notMineFix(n.Reason, fmt.Sprintf("#%d", n.PR), f.Host, f.RerunStoppedOn)
		if fix == "" {
			continue
		}
		why := strings.TrimSuffix(strings.TrimSpace(n.Why), ".")
		out = append(out, Item{Kind: CINotItsOwn, Ref: ref, Since: n.Since,
			Why: fmt.Sprintf("CI failed on %s, but not because of its change (%s). No builder is started for it.", ref, why), Fix: fix})
		have[ref] = true
	}
	return out
}
