package dispatch

import "testing"

func TestDecideNotMineFailure(t *testing.T) {
	t.Parallel()
	const why = "Fails because main is broken: waits for the fix"
	runDecideCases(t, []decideCase{
		{
			name: "a failure that isn't the pull request's starts no fixer and says why",
			edit: func(f *Facts) {
				f.CIFailing = []CIFailure{{PR: 11, Head: "ccc", Task: "#5", NotMine: why}}
			},
			want: want{held: []string{why}},
		},
		{
			name: "its own failure starts the fixer as before",
			edit: func(f *Facts) {
				f.CIFailing = []CIFailure{{PR: 11, Head: "ccc", Task: "#5"}}
			},
			want: want{rules: []Rule{RuleCIFailing}, none: true},
		},
		{
			name: "the fix-main pull request is never held as not its own",
			edit: func(f *Facts) {
				f.CIFailing = []CIFailure{{PR: 11, Head: "ccc", Task: "#5", FixMain: true, NotMine: why}}
			},
			want: want{rules: []Rule{RuleCIFailing}, notHeld: []string{why}},
		},
		{
			name: "a held task keeps its own hold, not this one",
			edit: func(f *Facts) {
				f.CIFailing = []CIFailure{{PR: 11, Head: "ccc", Task: "#5", TaskHeld: true, NotMine: why}}
			},
			want: want{none: true},
		},
	})
}
