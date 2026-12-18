package stuck

import (
	"strings"
	"testing"
	"time"
)

// Each reason gets its own item with its own words and one next action;
// a reason Stuck doesn't know, or no failure listed, gets none.
func TestNotMineItems(t *testing.T) {
	t.Parallel()
	base := func(n ...NotMineFailure) Facts {
		return Facts{Now: now, Events: recent, LastAsked: at(tick), MainTests: TestsPassing, NotMine: n}
	}
	for _, c := range []struct{ reason, why, fix string }{
		{NotMineMain, "Fails because main is broken: waits for the fix", "once main is fixed"},
		{NotMineShared, "Fails on other pull requests too: waits for the shared fix", "shared cause"},
		{NotMineFlaky, "Known flaky test: re-run", "Re-run the failed checks"},
		{NotMineUnfinished, "CI didn't finish: re-run", "Run it again"},
	} {
		got := Find(base(NotMineFailure{PR: 12, Reason: c.reason, Why: c.why, Since: at(time.Hour)}))
		if len(got) != 1 || got[0].Kind != CINotItsOwn || got[0].Ref != "PR #12" {
			t.Fatalf("%s: %+v", c.reason, got)
		}
		if !strings.Contains(got[0].Why, strings.TrimSuffix(strings.SplitN(c.why, ":", 2)[0], ".")) || !strings.Contains(got[0].Fix, c.fix) {
			t.Errorf("%s: why %q, fix %q", c.reason, got[0].Why, got[0].Fix)
		}
	}
	if got := Find(base(NotMineFailure{PR: 12, Reason: "other", Why: "x", Since: at(time.Hour)})); len(got) != 0 {
		t.Errorf("unknown reason: %+v", got)
	}
	if got := Find(base()); len(got) != 0 {
		t.Errorf("none listed: %+v", got)
	}
}

// The pull request's own failure (nothing marked) still gets the usual
// failing_not_fixed item; a marked one gets only ci_not_its_own, not both.
func TestNotMineReplacesFailingItem(t *testing.T) {
	t.Parallel()
	p := PR{Number: 12, HeadPushed: at(3 * time.Hour), Tests: TestsFailing, TestsSince: at(2 * time.Hour)}
	f := Facts{Now: now, Events: recent, LastAsked: at(tick), MainTests: TestsPassing, PRs: []PR{p}}
	own := Find(f)
	if len(own) != 1 || own[0].Kind == CINotItsOwn {
		t.Fatalf("own failure: %+v", own)
	}
	f.NotMine = []NotMineFailure{{PR: 12, Reason: NotMineFlaky, Why: "Known flaky test: re-run", Since: at(2 * time.Hour)}}
	if got := Find(f); len(got) != 1 || got[0].Kind != CINotItsOwn {
		t.Fatalf("not its own: %+v", got)
	}
}
