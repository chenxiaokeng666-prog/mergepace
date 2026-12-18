package stuck

import (
	"testing"
	"time"
)

// #6095: an approved pull request held only because main moved, with
// nothing coming to update it, is stuck after the same wait as other merge
// holds, with the fix for what is off; one with an update coming has no
// item (the caller leaves BehindMain unset).
func TestFindBehindMain(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		p    PR
		want []string
		fix  string
	}{
		"updates off": {PR{BehindMain: true, BehindMainFix: "Turn on branch updates", BehindMainSince: at(ApprovedNotMergedAfter + tick)}, []string{BehindMain}, "Turn on branch updates"},
		"train CI":    {PR{BehindMain: true, BehindMainFix: "CI doesn't run on merge train branches", BehindMainSince: at(ApprovedNotMergedAfter + tick)}, []string{BehindMain}, "CI doesn't run on merge train branches"},
		"update it":   {PR{BehindMain: true, BehindMainFix: "Update branch", BehindMainSince: at(ApprovedNotMergedAfter + tick)}, []string{BehindMain}, "Update branch"},
		"too soon":    {PR{BehindMain: true, BehindMainFix: "x", BehindMainSince: at(ApprovedNotMergedAfter - tick)}, nil, ""},
		// A plain "main moved" hold with no BehindMain facts: the usual approved-not-merged item, with no fix.
		"update due": {PR{HoldWhy: "main moved", HoldSince: at(ApprovedNotMergedAfter + tick)}, []string{ApprovedNotMerged}, ""},
	} {
		c.p.Number, c.p.MergeAllowed, c.p.Tests, c.p.HeadPushed = 5, true, TestsPassing, at(5*time.Hour)
		if c.p.HoldSince.IsZero() {
			c.p.HoldSince = c.p.BehindMainSince
		}
		if c.p.HoldWhy == "" {
			c.p.HoldWhy = "main moved"
		}
		f := Facts{Now: now, Events: recent, LastAsked: at(tick), MainTests: TestsPassing, MainTestsSince: at(10 * time.Hour), PRs: []PR{c.p}}
		items := Find(f)
		got := kindsOf(items)
		if len(got) != len(c.want) || (len(got) == 1 && got[0] != c.want[0]) {
			t.Errorf("%s: kinds %v, want %v", name, got, c.want)
			continue
		}
		if c.fix != "" && items[0].Fix != c.fix {
			t.Errorf("%s: fix %q, want %q", name, items[0].Fix, c.fix)
		}
	}
}

// A head whose CI was cancelled because the runner lost contact is
// ci_stopped with the fix to run CI again.
func TestFindRunnerLostIsCIStopped(t *testing.T) {
	t.Parallel()
	f := Facts{Now: now, Events: recent, LastAsked: at(tick), MainTests: TestsPassing, MainTestsSince: at(10 * time.Hour),
		PRs: []PR{{Number: 44, HeadPushed: at(3 * time.Hour), TestsSince: at(CIStoppedAfter + tick), Tests: TestsStopped}}}
	items := Find(f)
	if got := kindsOf(items); len(got) != 1 || got[0] != CIStopped || items[0].Fix == "" {
		t.Errorf("items %+v, want one ci_stopped with a fix", items)
	}
}
