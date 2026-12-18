package dispatch

import (
	"testing"
	"time"
)

// #4995: with one start slot and a free task, a pull request that needs a
// fixer (requested changes, or failing CI) gets the fixer, not the new-work
// builder.
func TestDecideFixerBeforeNewWork(t *testing.T) {
	t.Parallel()
	runDecideCases(t, []decideCase{
		{
			name: "requested changes take the one slot before a free task",
			edit: func(f *Facts) {
				f.PaceTarget = 1
				f.Launchers = map[Role]int{RoleBuilder: 1}
				f.FreeTask = true
				f.ChangesRequested = []ChangeRequest{{PR: 9, ReviewID: "r1", ReviewAt: ago(time.Hour), Task: "#3"}}
			},
			want: want{rules: []Rule{RuleChanges}},
		},
		{
			name: "failing CI takes the one slot before a free task",
			edit: func(f *Facts) {
				f.PaceTarget = 1
				f.Launchers = map[Role]int{RoleBuilder: 1}
				f.FreeTask = true
				f.CIFailing = []CIFailure{{PR: 11, Head: "ccc", Task: "#5"}}
			},
			want: want{rules: []Rule{RuleCIFailing}},
		},
		{
			name: "a merge conflict takes the one slot before a free task",
			edit: func(f *Facts) {
				f.PaceTarget = 1
				f.Launchers = map[Role]int{RoleBuilder: 1}
				f.FreeTask = true
				f.Conflicts = []Conflict{{PR: 13, Head: "ddd", Base: "main", Task: "#7"}}
			},
			want: want{rules: []Rule{RuleConflict}},
		},
		{
			name: "a free task alone takes the one slot (control)",
			edit: func(f *Facts) {
				f.PaceTarget = 1
				f.Launchers = map[Role]int{RoleBuilder: 1}
				f.FreeTask = true
			},
			want: want{rules: []Rule{RuleNewWork}},
		},
	})
}
