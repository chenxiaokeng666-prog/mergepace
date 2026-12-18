package dispatch

import (
	"testing"
)

func TestDecideSeveralRules(t *testing.T) {
	runDecideCases(t, []decideCase{
		// Several rules in one run: at most one start per rule.
		{
			name: "reviewer, merger and requested changes together",
			edit: func(f *Facts) {
				f.WaitingReview = []PRHead{{PR: 7, Head: "aaa"}, {PR: 10, Head: "ddd"}}
				f.ReadyToMerge = []PRHead{{PR: 8, Head: "bbb"}, {PR: 11, Head: "eee"}}
				f.ChangesRequested = []ChangeRequest{{PR: 9, ReviewID: "r1", Task: "#3"}, {PR: 12, ReviewID: "r2", Task: "#4"}}
			},
			want: want{rules: []Rule{RuleReview, RuleMerge, RuleChanges}},
		},
	})
}
