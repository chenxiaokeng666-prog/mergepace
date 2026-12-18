package dispatch

import (
	"testing"
	"time"
)

func TestDecideFixMainUnclaimedPerHead(t *testing.T) {
	t.Parallel()
	silent := func(head string) Start {
		return Start{Role: RoleBuilder, Rule: RuleFixMain, Task: FixMainTask, Head: head, Launcher: "cc", At: ago(30 * time.Minute), Ended: true, EndedAt: ago(25 * time.Minute)}
	}
	claimed := silent("h1")
	claimed.ClaimGranted = true
	runDecideCases(t, []decideCase{
		{
			name: "two unclaimed fixers on one red head: no third, hold names the launcher",
			edit: func(f *Facts) {
				f.MainRed, f.MainHead = true, "h1"
				f.Starts = []Start{silent("h1"), silent("h1")}
			},
			want: want{held: []string{"2 fixers for main ended without claiming anything: check the agent behind cc"}},
		},
		{
			name: "one unclaimed fixer: another starts",
			edit: func(f *Facts) {
				f.MainRed, f.MainHead = true, "h1"
				f.Starts = []Start{silent("h1")}
			},
			want: want{rules: []Rule{RuleFixMain}},
		},
		{
			name: "fixers that claimed don't count",
			edit: func(f *Facts) {
				f.MainRed, f.MainHead = true, "h1"
				f.Starts = []Start{claimed, claimed}
			},
			want: want{rules: []Rule{RuleFixMain}},
		},
		{
			name: "a new red head starts a fixer",
			edit: func(f *Facts) {
				f.MainRed, f.MainHead = true, "h2"
				f.Starts = []Start{silent("h1"), silent("h1")}
			},
			want: want{rules: []Rule{RuleFixMain}},
		},
	})
}
