package dispatch

import (
	"strings"
	"testing"
	"time"
)

// A fix start waits while claim_task would answer pace_reached for it (#6493):
// its run would find nothing. Starts that take no claim go on.
func TestDecideFixWaitsWhenFixClaimRefused(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		edit func(*Facts)
		rule Rule
	}{
		{"review changes", func(f *Facts) { f.ChangesRequested = []ChangeRequest{{PR: 9, ReviewID: "r1", Task: "#3"}} }, RuleChanges},
		{"failing CI", func(f *Facts) { f.CIFailing = []CIFailure{{PR: 9, Head: "ccc", Task: "#3"}} }, RuleCIFailing},
		{"conflict", func(f *Facts) { f.Conflicts = []Conflict{{PR: 11, Head: "ddd", Task: "#5"}} }, RuleConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := base()
			tc.edit(&f)
			f.ActiveAgents, f.PaceTarget = 3, 3
			if got := Decide(f); len(got.Starts) != 1 || got.Starts[0].Rule != tc.rule {
				t.Fatalf("without the fact: starts %+v, want one %s", got.Starts, tc.rule)
			}
			f.FixPaceReached = true
			got := Decide(f)
			if len(got.Starts) != 0 {
				t.Fatalf("starts %+v, want none while a fix claim is refused", got.Starts)
			}
			if !strings.Contains(holdText(got.Held), "starts when one finishes") {
				t.Errorf("held = %+v, want the line saying the fix waits", got.Held)
			}
		})
	}
}

func TestDecideMergeStartIgnoresFixPace(t *testing.T) {
	t.Parallel()
	f := base()
	f.FixPaceReached = true
	f.ReadyToMerge = []PRHead{{PR: 8, Head: "bbb"}}
	f.Now = f.Now.Add(time.Minute)
	if got := Decide(f); len(got.Starts) != 1 || got.Starts[0].Rule != RuleMerge {
		t.Errorf("starts %+v, want the merge start: it takes no claim", got.Starts)
	}
}
