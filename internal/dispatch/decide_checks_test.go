package dispatch

import (
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/pace"
)

// #5607: an approved pull request with passing tests that waits only for
// agent checks nobody reported gets one builder for that head.
func TestDecideChecksMissing(t *testing.T) {
	t.Parallel()
	missing := func(f *Facts) {
		f.ChecksMissing = []ChecksMissing{{PR: 12, Head: "eee", Task: "#6"}}
	}
	runDecideCases(t, []decideCase{
		{
			name: "no agent on it: one checks builder",
			edit: missing,
			want: want{rules: []Rule{RuleChecks}},
		},
		{
			name: "its task is held: none",
			edit: func(f *Facts) {
				f.ChecksMissing = []ChecksMissing{{PR: 12, Head: "eee", Task: "#6", TaskHeld: true}}
			},
			want: want{none: true},
		},
		{
			name: "a checks builder was started for this head and left: one more (#6458)",
			edit: func(f *Facts) {
				missing(f)
				f.Starts = checksTriedAt(12, "eee", "#6", 50*time.Minute)
			},
			want: want{rules: []Rule{RuleChecks}},
		},
		{
			name: "two checks builders left since the base moved: no third",
			edit: func(f *Facts) {
				missing(f)
				f.Starts = checksTriedAt(12, "eee", "#6", 50*time.Minute, 30*time.Minute)
			},
			want: want{none: true},
		},
		{
			name: "two left before the base moved: another round",
			edit: func(f *Facts) {
				missing(f)
				f.Starts = checksTriedAt(12, "eee", "#6", 3*time.Hour, 2*time.Hour)
			},
			want: want{rules: []Rule{RuleChecks}},
		},
		{
			name: "MaxFixTriesPerHead in all: none, however the base moved",
			edit: func(f *Facts) {
				missing(f)
				for i := range MaxFixTriesPerHead {
					f.Starts = append(f.Starts, checksTriedAt(12, "eee", "#6", time.Duration(5-i)*time.Hour)...)
				}
			},
			want: want{none: true},
		},
		{
			name: "a checks start refused its claim for this head: one more",
			edit: func(f *Facts) {
				missing(f)
				f.Starts = []Start{{Role: RoleBuilder, Rule: RuleChecks, PR: 12, Head: "eee", Task: "#6", At: ago(time.Hour)}}
			},
			want: want{rules: []Rule{RuleChecks}},
		},
		{
			name: "MaxRefusedFixStarts refused for this head: none",
			edit: func(f *Facts) {
				missing(f)
				for i := range MaxRefusedFixStarts {
					f.Starts = append(f.Starts, Start{Role: RoleBuilder, Rule: RuleChecks, PR: 12, Head: "eee", Task: "#6", At: ago(time.Duration(i+1) * time.Hour)})
				}
			},
			want: want{held: []string{"ended without claiming anything"}},
		},
		{
			name: "MaxRefusedFixStarts builders refused their claim: none more, and the hold says why",
			edit: func(f *Facts) {
				missing(f)
				f.Starts = append(f.Starts, endedRefusedChecksStarts(MaxRefusedFixStarts)...)
				f.OpenPRs = map[int]bool{} // #50 is gone, so no wait for its files says why
			},
			want: want{held: []string{"4 builders started to fix it got no claim"}},
		},
		{
			name: "MaxRefusedFixStarts refused but a fixer is running: no hold",
			edit: func(f *Facts) {
				missing(f)
				f.Starts = append(f.Starts, endedRefusedChecksStarts(MaxRefusedFixStarts)...)
				f.Starts = append(f.Starts, Start{Role: RoleBuilder, Rule: RuleChecks, PR: 12, Head: "eee", Task: "#6", At: ago(time.Minute), CalledIn: true, LastSeen: ago(time.Minute), ClaimGranted: true})
			},
			want: want{none: true},
		},
		{
			name: "MaxRefusedFixStarts refused for an older head: this head starts from zero",
			edit: func(f *Facts) {
				missing(f)
				for _, s := range endedRefusedChecksStarts(MaxRefusedFixStarts) {
					s.Head = "old"
					f.Starts = append(f.Starts, s)
				}
			},
			want: want{rules: []Rule{RuleChecks}},
		},
		{
			name: "below MaxRefusedFixStarts refused: one more starts",
			edit: func(f *Facts) {
				missing(f)
				f.Starts = append(f.Starts, endedRefusedChecksStarts(MaxRefusedFixStarts-1)...)
				f.OpenPRs = map[int]bool{} // #50 merged since
			},
			want: want{rules: []Rule{RuleChecks}},
		},
		{
			name: "held at the open pull request limit: the checks builder still starts",
			edit: func(f *Facts) {
				missing(f)
				f.FreeTask, f.FreeTasks = true, 1
				f.OpenLimit = pace.OpenLimit{Limit: 8, PerHour: 4, Open: 8}
			},
			want: want{rules: []Rule{RuleChecks}, held: []string{"Landing is the limit"}},
		},
		{
			name: "a checks start for an older head: this head gets its own",
			edit: func(f *Facts) {
				missing(f)
				f.Starts = []Start{{Role: RoleBuilder, Rule: RuleChecks, PR: 12, Head: "old", Task: "#6", At: ago(time.Hour), Ended: true, ClaimGranted: true}}
			},
			want: want{rules: []Rule{RuleChecks}},
		},
		{
			name: "a fixer is running on the pull request: none",
			edit: func(f *Facts) {
				missing(f)
				f.Starts = []Start{{Role: RoleBuilder, Rule: RuleCIFailing, PR: 12, Head: "eee", Task: "#6", At: ago(time.Minute), CalledIn: true, LastSeen: ago(time.Minute)}}
			},
			want: want{none: true},
		},
	})
}

// checksTriedAt is one checks builder for pr at head (task), started each
// of ats ago, that called in, got its claim and ended without a report.
func checksTriedAt(pr int, head, task string, ats ...time.Duration) []Start {
	var out []Start
	for _, a := range ats {
		out = append(out, Start{Role: RoleBuilder, Rule: RuleChecks, PR: pr, Head: head, Task: task, At: ago(a), CalledIn: true, LastSeen: ago(a - 10*time.Minute), Ended: true, ClaimGranted: true})
	}
	return out
}

// endedRefusedChecksStarts is n checks builders for PR 12's head that called in
// and ended, each refused its claim because #50 held a file.
func endedRefusedChecksStarts(n int) []Start {
	var out []Start
	for i := range n {
		at := ago(time.Duration(i+1) * time.Hour)
		out = append(out, Start{Role: RoleBuilder, Rule: RuleChecks, PR: 12, Head: "eee", Task: "#6", At: at, CalledIn: true, LastSeen: at, Ended: true, HeldBy: 50, HeldFile: "a_test.go"})
	}
	return out
}

// The hold for a pull request at the refused-starts limit is added once per
// run (#6584).
func TestDecideChecksRefusedHoldOnce(t *testing.T) {
	t.Parallel()
	f := base()
	f.ChecksMissing = []ChecksMissing{{PR: 12, Head: "eee", Task: "#6"}}
	f.Starts = endedRefusedChecksStarts(MaxRefusedFixStarts)
	f.OpenPRs = map[int]bool{}
	n := 0
	for _, h := range Decide(f).Held {
		if h.Reason == HeldSilentFixer && h.PR == 12 {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d holds for the pull request, want 1", n)
	}
}
