package dispatch

import (
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/launcher"
)

// heldBy is the first hold with code (Code or Reason), or false.
func heldBy(d Decision, code HoldCode) (Hold, bool) {
	for _, h := range d.Held {
		if h.Code == code || h.Reason == code {
			return h, true
		}
	}
	return Hold{}, false
}

// The budget hold says how many starts are used of how many, and when the
// next one is allowed: when enough of the counted starts are a day old
// (#883).
func TestBudgetHoldCarriesNumbers(t *testing.T) {
	f := base()
	f.Budget, f.StartsToday = 3, 4 // the budget was lowered below the starts made
	f.Counted = []time.Time{ago(2 * time.Hour), ago(20 * time.Hour), ago(time.Hour), ago(10 * time.Hour)}
	f.FreeTask = true
	h, ok := heldBy(Decide(f), HoldBudget)
	if !ok {
		t.Fatalf("no budget hold: %s", holdText(Decide(f).Held))
	}
	// Two of the four must leave the window: the 20 h and then the 10 h one.
	if h.Used != 4 || h.Limit != 3 || !h.Resets.Equal(ago(10*time.Hour).Add(BudgetWindow)) {
		t.Errorf("hold = used %d, limit %d, resets %v; want 4, 3, %v", h.Used, h.Limit, h.Resets, ago(10*time.Hour).Add(BudgetWindow))
	}
	if _, ok := heldBy(Decide(f), HeldBudgetNear); ok {
		t.Error("a used-up budget also gave the 80% notice")
	}
}

// The budget used up by this run's own starts counts them, made now.
func TestBudgetHoldCountsThisRunsStarts(t *testing.T) {
	f := base()
	f.Budget, f.StartsToday = 2, 1
	f.Counted = []time.Time{ago(5 * time.Hour)}
	f.WaitingReview = []PRHead{{PR: 7, Head: "aaa"}}
	f.ReadyToMerge = []PRHead{{PR: 8, Head: "bbb"}}
	d := Decide(f)
	h, ok := heldBy(d, HoldBudget)
	if !ok || len(d.Starts) != 1 {
		t.Fatalf("starts %d, held: %s", len(d.Starts), holdText(d.Held))
	}
	if h.Used != 2 || h.Limit != 2 || !h.Resets.Equal(ago(5*time.Hour).Add(BudgetWindow)) {
		t.Errorf("hold = used %d, limit %d, resets %v", h.Used, h.Limit, h.Resets)
	}
}

// Without the start times, the hold can't say when it resets.
func TestBudgetHoldResetUnknown(t *testing.T) {
	f := base()
	f.StartsToday = 24
	h, ok := heldBy(Decide(f), HoldBudget)
	if !ok || h.Used != 24 || h.Limit != 24 || !h.Resets.IsZero() {
		t.Errorf("hold = %+v, %v", h, ok)
	}
}

// From 80% of the budget, a notice that starts nothing less and isn't a
// start held back (no Code, so no start_held event).
func TestBudgetNearNotice(t *testing.T) {
	for _, tc := range []struct {
		used, budget int
		want         bool
	}{{19, 24, false}, {20, 24, true}, {23, 24, true}, {4, 5, true}, {3, 5, false}} {
		f := base()
		f.Budget, f.StartsToday = tc.budget, tc.used
		f.FreeTask = true
		d := Decide(f)
		h, ok := heldBy(d, HeldBudgetNear)
		if ok != tc.want {
			t.Errorf("%d of %d: notice %v, want %v", tc.used, tc.budget, ok, tc.want)
			continue
		}
		if !ok {
			continue
		}
		if h.Code != "" || h.Used != tc.used || h.Limit != tc.budget {
			t.Errorf("%d of %d: notice = %+v", tc.used, tc.budget, h)
		}
		if len(d.Starts) != 1 {
			t.Errorf("%d of %d: the notice held the start back: %s", tc.used, tc.budget, holdText(d.Held))
		}
	}
}

// "Reviewers at once" holding a review has its own code, about the
// reviewer and the pull request.
func TestReviewParallelHoldCode(t *testing.T) {
	f := base()
	f.ReviewParallel = 1
	f.WaitingReview = []PRHead{{PR: 8, Head: "bbb"}}
	f.Starts = []Start{{Role: RoleReviewer, Rule: RuleReview, PR: 7, Head: "aaa", At: ago(5 * time.Minute)}}
	h, ok := heldBy(Decide(f), HoldReviewParallel)
	if !ok || h.Role != RoleReviewer || h.PR != 8 {
		t.Errorf("hold = %+v, %v", h, ok)
	}
}

// The runner gives the budget hold's numbers, and when it resets, to
// Held, which the notifications read (#883).
func TestRunHeldCarriesBudget(t *testing.T) {
	h := newHarness(t)
	h.addLauncher("l-builder00001", "acme/app", launcher.RoleBuilder)
	for i := 0; i < DefaultBudget; i++ {
		h.addStart("s-"+string(rune('a'+i%26))+string(rune('a'+i/26))+"00000000", "l-builder00001", launcher.RoleBuilder, time.Duration(i+1)*time.Minute, launcher.ResultSent)
	}
	h.freeTask()
	h.run()
	var got *HeldReason
	for _, r := range h.runner.Held("acme/app") {
		if r.Code == HoldBudget {
			got = &r
		}
	}
	if got == nil {
		t.Fatalf("no budget hold: %+v", h.runner.Held("acme/app"))
	}
	// The oldest start was made 24 minutes before the run.
	want := h.clock.Now().Add(-time.Duration(DefaultBudget) * time.Minute).Add(BudgetWindow)
	if got.Used != DefaultBudget || got.Limit != DefaultBudget || !got.Resets.Equal(want) {
		t.Errorf("held = used %d, limit %d, resets %v; want %d, %d, %v", got.Used, got.Limit, got.Resets, DefaultBudget, DefaultBudget, want)
	}
}
