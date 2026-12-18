package dispatch

import (
	"testing"
	"time"
)

func TestDecideRedCIAndConflicts(t *testing.T) {
	runDecideCases(t, []decideCase{
		// Red CI on an agent's pull request.
		{
			name: "failing CI starts one builder",
			edit: func(f *Facts) {
				f.CIFailing = []CIFailure{{PR: 11, Head: "ccc", Task: "#5"}}
			},
			want: want{rules: []Rule{RuleCIFailing}},
		},
		{
			name: "failing CI with the task held starts nothing",
			edit: func(f *Facts) {
				f.CIFailing = []CIFailure{{PR: 11, Head: "ccc", Task: "#5", TaskHeld: true}}
			},
			want: want{none: true},
		},
		{
			name: "a builder that stopped without a fix is tried once more for the same failing head (#1046)",
			edit: func(f *Facts) {
				f.CIFailing = []CIFailure{{PR: 11, Head: "ccc", Task: "#5"}}
				f.Starts = []Start{{Role: RoleBuilder, Rule: RuleCIFailing, PR: 11, Head: "ccc", Task: "#5", At: ago(3 * time.Hour)}}
			},
			want: want{rules: []Rule{RuleCIFailing}},
		},
		{
			name: "no third builder for the same failing head",
			edit: func(f *Facts) {
				f.LastMerge = ago(7 * time.Hour) // the base hasn't moved since the tries
				f.CIFailing = []CIFailure{{PR: 11, Head: "ccc", Task: "#5"}}
				f.Starts = []Start{
					{Role: RoleBuilder, Rule: RuleCIFailing, PR: 11, Head: "ccc", Task: "#5", At: ago(5 * time.Hour), ClaimGranted: true},
					{Role: RoleBuilder, Rule: RuleCIFailing, PR: 11, Head: "ccc", Task: "#5", At: ago(3 * time.Hour), ClaimGranted: true},
				}
			},
			want: want{none: true},
		},
		{
			// #3831, #6575: two starts that ended with no claim and no push
			// never tried, and a third would end the same way: none more,
			// and a hold says where to look.
			name: "two starts that ended without a claim hold the pull request",
			edit: func(f *Facts) {
				f.CIFailing = []CIFailure{{PR: 11, Head: "ccc", Task: "#5"}}
				f.Starts = []Start{
					{Role: RoleBuilder, Rule: RuleCIFailing, PR: 11, Head: "ccc", Task: "#5", At: ago(5 * time.Hour), CalledIn: true, Ended: true},
					{Role: RoleBuilder, Rule: RuleCIFailing, PR: 11, Head: "ccc", Task: "#5", At: ago(3 * time.Hour), CalledIn: true, Ended: true},
				}
			},
			want: want{held: []string{"2 builders ended without claiming anything"}},
		},
		{
			name: "starts that never got a claim still stop at the backstop",
			edit: func(f *Facts) {
				f.CIFailing = []CIFailure{{PR: 11, Head: "ccc", Task: "#5"}}
				for i := 0; i < MaxRefusedFixStarts; i++ {
					f.Starts = append(f.Starts, Start{Role: RoleBuilder, Rule: RuleCIFailing, PR: 11, Head: "ccc", Task: "#5", At: ago(time.Duration(10+i) * time.Hour), CalledIn: true, Ended: true})
				}
			},
			want: want{held: []string{"ended without claiming anything"}},
		},
		{
			// #3818: two builders refused their claim for files an open pull
			// request held never tried; once the files are free a third starts.
			name: "builders refused for held files don't use up the tries",
			edit: func(f *Facts) {
				f.CIFailing = []CIFailure{{PR: 11, Head: "ccc", Task: "#5"}}
				f.Starts = []Start{
					{Role: RoleBuilder, Rule: RuleCIFailing, PR: 11, Head: "ccc", Task: "#5", At: ago(5 * time.Hour), CalledIn: true, LastSeen: ago(5 * time.Hour), Ended: true, HeldBy: 50, HeldFile: "a_test.go"},
					{Role: RoleBuilder, Rule: RuleCIFailing, PR: 11, Head: "ccc", Task: "#5", At: ago(3 * time.Hour), CalledIn: true, LastSeen: ago(3 * time.Hour), Ended: true, HeldBy: 50, HeldFile: "a_test.go"},
				}
				f.OpenPRs = map[int]bool{} // #50 merged since
			},
			want: want{rules: []Rule{RuleCIFailing}},
		},
		{
			// #4032: while the pull request that held the file is still
			// open, another builder would be refused the same way.
			name: "a CI builder refused for files an open pull request holds: none more until it closes",
			edit: func(f *Facts) {
				f.CIFailing = []CIFailure{{PR: 11, Head: "ccc", Task: "#5"}}
				f.Starts = []Start{
					{Role: RoleBuilder, Rule: RuleCIFailing, PR: 11, Head: "ccc", Task: "#5", At: ago(time.Minute), CalledIn: true, LastSeen: ago(time.Minute), Ended: true, HeldBy: 50, HeldFile: "a_test.go"},
				}
				f.OpenPRs = map[int]bool{50: true}
			},
			want: want{held: []string{"Waiting for #50: it holds a_test.go that #11's fix needs."}},
		},
		{
			// #4032: one start per head whatever the reason: a conflict
			// builder refused on this head holds the CI fix too.
			name: "a builder refused for another reason on the same head holds the CI fix",
			edit: func(f *Facts) {
				f.CIFailing = []CIFailure{{PR: 11, Head: "ccc", Task: "#5"}}
				f.Starts = []Start{
					{Role: RoleBuilder, Rule: RuleConflict, PR: 11, Head: "ccc", Task: "#5", At: ago(time.Minute), CalledIn: true, LastSeen: ago(time.Minute), Ended: true, HeldBy: 50},
				}
				f.OpenPRs = map[int]bool{50: true}
			},
			want: want{held: []string{"Waiting for #50: it holds a file that #11's fix needs."}},
		},
		{
			name: "a builder refused on an older head holds nothing",
			edit: func(f *Facts) {
				f.CIFailing = []CIFailure{{PR: 11, Head: "ccc", Task: "#5"}}
				f.Starts = []Start{
					{Role: RoleBuilder, Rule: RuleCIFailing, PR: 11, Head: "bbb", Task: "#5", At: ago(time.Hour), CalledIn: true, LastSeen: ago(time.Hour), Ended: true, HeldBy: 50},
				}
				f.OpenPRs = map[int]bool{50: true}
			},
			want: want{rules: []Rule{RuleCIFailing}},
		},
		{
			name: "refused CI builders stop at MaxRefusedFixStarts",
			edit: func(f *Facts) {
				f.CIFailing = []CIFailure{{PR: 11, Head: "ccc", Task: "#5"}}
				f.Starts = []Start{
					{Role: RoleBuilder, Rule: RuleCIFailing, PR: 11, Head: "ccc", Task: "#5", At: ago(2 * time.Hour), CalledIn: true, LastSeen: ago(2 * time.Hour), Ended: true, HeldBy: 50, HeldFile: "a_test.go"},
					{Role: RoleBuilder, Rule: RuleCIFailing, PR: 11, Head: "ccc", Task: "#5", At: ago(3 * time.Hour), CalledIn: true, LastSeen: ago(3 * time.Hour), Ended: true, HeldBy: 50, HeldFile: "a_test.go"},
					{Role: RoleBuilder, Rule: RuleCIFailing, PR: 11, Head: "ccc", Task: "#5", At: ago(4 * time.Hour), CalledIn: true, LastSeen: ago(4 * time.Hour), Ended: true, HeldBy: 50, HeldFile: "a_test.go"},
					{Role: RoleBuilder, Rule: RuleCIFailing, PR: 11, Head: "ccc", Task: "#5", At: ago(5 * time.Hour), CalledIn: true, LastSeen: ago(5 * time.Hour), Ended: true, HeldBy: 50, HeldFile: "a_test.go"},
				}
				f.OpenPRs = map[int]bool{} // #50 is gone, so no wait for its files says why
			},
			want: want{held: []string{"4 builders started to fix it got no claim"}},
		},
		{
			name: "a refused builder and a real try still stop at the limit",
			edit: func(f *Facts) {
				f.LastMerge = ago(7 * time.Hour) // the base hasn't moved since the tries
				f.CIFailing = []CIFailure{{PR: 11, Head: "ccc", Task: "#5"}}
				f.Starts = []Start{
					{Role: RoleBuilder, Rule: RuleCIFailing, PR: 11, Head: "ccc", Task: "#5", At: ago(6 * time.Hour), HeldMain: true},
					{Role: RoleBuilder, Rule: RuleCIFailing, PR: 11, Head: "ccc", Task: "#5", At: ago(5 * time.Hour), ClaimGranted: true},
					{Role: RoleBuilder, Rule: RuleCIFailing, PR: 11, Head: "ccc", Task: "#5", At: ago(3 * time.Hour), ClaimGranted: true},
				}
			},
			want: want{none: true},
		},
		{
			name: "a new failing head gets a builder",
			edit: func(f *Facts) {
				f.CIFailing = []CIFailure{{PR: 11, Head: "ddd", Task: "#5"}}
				f.Starts = []Start{{Role: RoleBuilder, Rule: RuleCIFailing, PR: 11, Head: "ccc", Task: "#5", At: ago(3 * time.Hour)}}
			},
			want: want{rules: []Rule{RuleCIFailing}},
		},
		{
			name: "requested changes and red CI on one pull request: one builder",
			edit: func(f *Facts) {
				f.ChangesRequested = []ChangeRequest{{PR: 11, ReviewID: "r1", Task: "#5"}}
				f.CIFailing = []CIFailure{{PR: 11, Head: "ccc", Task: "#5"}}
			},
			want: want{rules: []Rule{RuleChanges}},
		},
		{
			name: "a builder started for requested changes a minute ago: no CI-failing builder for the same pull request",
			edit: func(f *Facts) {
				f.CIFailing = []CIFailure{{PR: 11, Head: "ccc", Task: "#5"}}
				f.Starts = []Start{{Role: RoleBuilder, Rule: RuleChanges, PR: 11, ReviewID: "r1", Task: "#5", At: ago(time.Minute)}}
			},
			want: want{none: true},
		},
		{
			name: "a CI-failing builder that called in but hasn't claimed: no builder for requested changes",
			edit: func(f *Facts) {
				f.ChangesRequested = []ChangeRequest{{PR: 11, ReviewID: "r1", Task: "#5"}}
				f.Starts = []Start{{Role: RoleBuilder, Rule: RuleCIFailing, PR: 11, Head: "ccc", Task: "#5", At: ago(2 * time.Minute), CalledIn: true, LastSeen: ago(time.Minute)}}
			},
			want: want{held: []string{"for #11's requested changes is already on its way"}},
		},
		{
			name: "a long-finished CI-failing builder doesn't hold back requested changes",
			edit: func(f *Facts) {
				f.ChangesRequested = []ChangeRequest{{PR: 11, ReviewID: "r1", Task: "#5"}}
				f.Starts = []Start{{Role: RoleBuilder, Rule: RuleCIFailing, PR: 11, Head: "ccc", Task: "#5", At: ago(3 * time.Hour), CalledIn: true, LastSeen: ago(2 * time.Hour)}}
			},
			want: want{rules: []Rule{RuleChanges}},
		},
		{
			name: "main broken: the fixer, not the pull request failing as main does (#4738)",
			edit: func(f *Facts) {
				f.MainRed = true
				f.MainFailed = mainsTestA
				f.CIFailing = []CIFailure{{PR: 11, Head: "ccc", Task: "#5", Failed: mainsTestA}}
			},
			want: want{rules: []Rule{RuleFixMain}, held: []string{"Waits for main to be fixed", "Main is broken"}},
		},
		{
			name: "main broken: the fixer, and a builder for the pull request whose failures can't be read (#4738)",
			edit: func(f *Facts) {
				f.MainRed = true
				f.MainFailed = mainsTestA
				f.CIFailing = []CIFailure{{PR: 11, Head: "ccc", Task: "#5"}}
			},
			want: want{rules: []Rule{RuleFixMain, RuleCIFailing}, held: []string{"Main is broken"}},
		},

		// A merge conflict on an agent's pull request (#536).
		{
			name: "a merge conflict starts one builder",
			edit: func(f *Facts) {
				f.Conflicts = []Conflict{{PR: 12, Head: "eee", Base: "main", Task: "#6"}}
			},
			want: want{rules: []Rule{RuleConflict}},
		},
		{
			name: "a pull request held because main moved starts one builder (#3806)",
			edit: func(f *Facts) {
				f.Conflicts = []Conflict{{PR: 12, Head: "eee", Base: "main", Task: "#6", Moved: true}}
			},
			want: want{rules: []Rule{RuleConflict}},
		},
		{
			name: "a moved base already tried on this head starts nothing more",
			edit: func(f *Facts) {
				f.Conflicts = []Conflict{{PR: 12, Head: "eee", Base: "main", Task: "#6", Moved: true}}
				f.Starts = []Start{{Role: RoleBuilder, Rule: RuleConflict, PR: 12, Head: "eee", Task: "#6", At: ago(2 * time.Minute)}}
			},
			want: want{none: true},
		},
		{
			name: "a merge conflict with the task held starts nothing",
			edit: func(f *Facts) {
				f.Conflicts = []Conflict{{PR: 12, Head: "eee", Base: "main", Task: "#6", TaskHeld: true}}
			},
			want: want{none: true},
		},
		{
			name: "no second builder for the same conflicted head",
			edit: func(f *Facts) {
				f.Conflicts = []Conflict{{PR: 12, Head: "eee", Base: "main", Task: "#6"}}
				f.Starts = []Start{{Role: RoleBuilder, Rule: RuleConflict, PR: 12, Head: "eee", Task: "#6", At: ago(3 * time.Hour), CalledIn: true, LastSeen: ago(3 * time.Hour), ClaimGranted: true}}
			},
			want: want{none: true},
		},
		{
			name: "a conflict builder refused for held files didn't try: another starts",
			edit: func(f *Facts) {
				f.Conflicts = []Conflict{{PR: 12, Head: "eee", Base: "main", Task: "#6"}}
				f.Starts = []Start{{Role: RoleBuilder, Rule: RuleConflict, PR: 12, Head: "eee", Task: "#6", At: ago(3 * time.Hour), CalledIn: true, LastSeen: ago(3 * time.Hour), Ended: true, HeldBy: 50, HeldFile: "x.go"}}
				f.OpenPRs = map[int]bool{} // #50 merged since
			},
			want: want{rules: []Rule{RuleConflict}},
		},
		{
			// #4032: #3897 got three refused builders within a minute.
			name: "a conflict builder refused for files an open pull request holds: none more until it closes",
			edit: func(f *Facts) {
				f.Conflicts = []Conflict{{PR: 12, Head: "eee", Base: "main", Task: "#6", Moved: true}}
				f.Starts = []Start{{Role: RoleBuilder, Rule: RuleConflict, PR: 12, Head: "eee", Task: "#6", At: ago(30 * time.Second), CalledIn: true, LastSeen: ago(30 * time.Second), Ended: true, HeldBy: 50, HeldFile: "x.go"}}
			},
			// OpenPRs not read: #50 counts as open (fail closed).
			want: want{held: []string{"Waiting for #50: it holds x.go that #12's fix needs."}},
		},
		{
			name: "refused conflict builders stop at MaxRefusedFixStarts",
			edit: func(f *Facts) {
				f.Conflicts = []Conflict{{PR: 12, Head: "eee", Base: "main", Task: "#6"}}
				f.Starts = []Start{
					{Role: RoleBuilder, Rule: RuleConflict, PR: 12, Head: "eee", Task: "#6", At: ago(2 * time.Hour), CalledIn: true, LastSeen: ago(2 * time.Hour), Ended: true, HeldBy: 50, HeldFile: "a_test.go"},
					{Role: RoleBuilder, Rule: RuleConflict, PR: 12, Head: "eee", Task: "#6", At: ago(3 * time.Hour), CalledIn: true, LastSeen: ago(3 * time.Hour), Ended: true, HeldBy: 50, HeldFile: "a_test.go"},
					{Role: RoleBuilder, Rule: RuleConflict, PR: 12, Head: "eee", Task: "#6", At: ago(4 * time.Hour), CalledIn: true, LastSeen: ago(4 * time.Hour), Ended: true, HeldBy: 50, HeldFile: "a_test.go"},
					{Role: RoleBuilder, Rule: RuleConflict, PR: 12, Head: "eee", Task: "#6", At: ago(5 * time.Hour), CalledIn: true, LastSeen: ago(5 * time.Hour), Ended: true, HeldBy: 50, HeldFile: "a_test.go"},
				}
			},
			want: want{none: true},
		},
		{
			name: "a conflict still there on a new head gets one more builder",
			edit: func(f *Facts) {
				f.Conflicts = []Conflict{{PR: 12, Head: "fff", Base: "main", Task: "#6"}}
				f.Starts = []Start{{Role: RoleBuilder, Rule: RuleConflict, PR: 12, Head: "eee", Task: "#6", At: ago(3 * time.Hour), CalledIn: true, LastSeen: ago(3 * time.Hour)}}
			},
			want: want{rules: []Rule{RuleConflict}},
		},
		{
			name: "a conflict on a new head waits while the last conflict builder still runs",
			edit: func(f *Facts) {
				f.Conflicts = []Conflict{{PR: 12, Head: "fff", Base: "main", Task: "#6"}}
				f.Starts = []Start{{Role: RoleBuilder, Rule: RuleConflict, PR: 12, Head: "eee", Task: "#6", At: ago(2 * time.Minute)}}
			},
			want: want{none: true},
		},
		{
			name: "requested changes and a conflict on one pull request: one builder",
			edit: func(f *Facts) {
				f.ChangesRequested = []ChangeRequest{{PR: 12, ReviewID: "r1", Task: "#6"}}
				f.Conflicts = []Conflict{{PR: 12, Head: "eee", Base: "main", Task: "#6"}}
			},
			want: want{rules: []Rule{RuleChanges}},
		},
		{
			name: "red CI and a conflict on one pull request: one builder",
			edit: func(f *Facts) {
				f.CIFailing = []CIFailure{{PR: 12, Head: "eee", Task: "#6"}}
				f.Conflicts = []Conflict{{PR: 12, Head: "eee", Base: "main", Task: "#6"}}
			},
			want: want{rules: []Rule{RuleCIFailing}},
		},
		{
			name: "a conflict builder that called in but hasn't claimed: no builder for requested changes",
			edit: func(f *Facts) {
				f.ChangesRequested = []ChangeRequest{{PR: 12, ReviewID: "r1", Task: "#6"}}
				f.Starts = []Start{{Role: RoleBuilder, Rule: RuleConflict, PR: 12, Head: "eee", Task: "#6", At: ago(2 * time.Minute), CalledIn: true, LastSeen: ago(time.Minute)}}
			},
			want: want{held: []string{"for #12's requested changes is already on its way"}},
		},
		{
			name: "a conflict builder still running: no CI-failing builder for the same pull request",
			edit: func(f *Facts) {
				f.CIFailing = []CIFailure{{PR: 12, Head: "eee", Task: "#6"}}
				f.Starts = []Start{{Role: RoleBuilder, Rule: RuleConflict, PR: 12, Head: "eee", Task: "#6", At: ago(time.Minute)}}
			},
			want: want{none: true},
		},
		{
			name: "main broken: the fixer first, then the conflicted pull request's builder (#3939)",
			edit: func(f *Facts) {
				f.MainRed = true
				f.Conflicts = []Conflict{{PR: 12, Head: "eee", Base: "main", Task: "#6"}}
			},
			want: want{rules: []Rule{RuleFixMain, RuleConflict}, held: []string{"Main is broken"}},
		},
	})
}

func TestDecideConflictStart(t *testing.T) {
	f := base()
	f.Conflicts = []Conflict{{PR: 12, Head: "eee", Base: "release", Task: "#6", Tier: TierStrong}}
	f.LauncherTiers = map[Role]map[Tier]int{RoleBuilder: {TierStrong: 1}, RoleReviewer: {TierStandard: 1}}
	got := Decide(f).Starts
	if len(got) != 1 {
		t.Fatalf("got %d starts, want 1: %+v", len(got), got)
	}
	s := got[0]
	if s.Rule != RuleConflict || s.Role != RoleBuilder || s.PR != 12 || s.Head != "eee" || s.Task != "#6" || s.Tier != TierStrong {
		t.Errorf("start = %+v", s)
	}
	want := "Mergepace started you: pull request #12 in acme/app has a merge conflict with `release`. Merge `release` into its branch (no rebase, no force-push), fix the conflicts and push."
	if s.Reason != want+" This is a strong task. "+hint {
		t.Errorf("reason = %q, want %q", s.Reason, want)
	}
}
