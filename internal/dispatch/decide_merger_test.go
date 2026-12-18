package dispatch

import (
	"testing"
	"time"
)

func TestDecideMerger(t *testing.T) {
	runDecideCases(t, []decideCase{
		// Rule 4: merger.
		{
			name: "ready pull request starts one merger",
			edit: func(f *Facts) {
				f.ReadyToMerge = []PRHead{{PR: 8, Head: "bbb"}}
			},
			want: want{rules: []Rule{RuleMerge}},
		},
		{
			name: "at most one merger start per head",
			edit: func(f *Facts) {
				f.ReadyToMerge = []PRHead{{PR: 8, Head: "bbb"}}
				f.Starts = []Start{{Role: RoleBuilder, Rule: RuleMerge, PR: 8, Head: "bbb", At: ago(time.Hour), CalledIn: true}}
			},
			want: want{none: true},
		},
	})
}
