package dispatch

import (
	"strings"
	"testing"
	"time"
)

// #6458 gap 2: a red pull request whose fixers stopped before the base
// moved gets another round, told to merge the base first; the tries stay
// bounded per head.
func TestDecideCIFailingAfterBaseMoved(t *testing.T) {
	t.Parallel()
	tried := func(f *Facts, at ...time.Duration) {
		f.CIFailing = []CIFailure{{PR: 11, Head: "ccc", Task: "#5"}}
		for _, a := range at {
			f.Starts = append(f.Starts, Start{Role: RoleBuilder, Rule: RuleCIFailing, PR: 11, Head: "ccc", Task: "#5", At: ago(a), CalledIn: true, Ended: true, ClaimGranted: true})
		}
	}
	runDecideCases(t, []decideCase{
		{
			name: "two tries before the last merge: one more",
			edit: func(f *Facts) { tried(f, 3*time.Hour, 2*time.Hour) },
			want: want{rules: []Rule{RuleCIFailing}},
		},
		{
			name: "two tries since the last merge: none",
			edit: func(f *Facts) { tried(f, 40*time.Minute, 20*time.Minute) },
			want: want{none: true},
		},
		{
			name: "MaxFixTriesPerHead in all: none, though the base moved",
			edit: func(f *Facts) { tried(f, 5*time.Hour, 4*time.Hour, 3*time.Hour, 2*time.Hour) },
			want: want{none: true},
		},
	})
	f := base()
	tried(&f, 3*time.Hour, 2*time.Hour)
	got := Decide(f)
	if len(got.Starts) != 1 || !strings.Contains(got.Starts[0].Reason, "has moved since: merge it into the branch first") {
		t.Fatalf("starts = %+v, want one told to merge the moved base first", got.Starts)
	}
	f = base()
	f.CIFailing = []CIFailure{{PR: 11, Head: "ccc", Task: "#5"}}
	if got := Decide(f); len(got.Starts) != 1 || strings.Contains(got.Starts[0].Reason, "has moved since") {
		t.Fatalf("starts = %+v, want a first fixer without the moved-base note", got.Starts)
	}
}

// #6458 gap 2: several red pull requests failing the same test are named as
// one shared cause.
func TestDecideSharedFailure(t *testing.T) {
	t.Parallel()
	failing := func(pr int, tests ...string) CIFailure {
		return CIFailure{PR: pr, Head: "h", Task: "#1", TaskHeld: true, Failed: []FailedJob{{Name: "test", Tests: tests}}}
	}
	f := base()
	f.CIFailing = []CIFailure{failing(14, "TestActorGuard"), failing(12, "TestActorGuard", "TestOther"), failing(13, "TestActorGuard"), failing(15, "TestOther")}
	got := Decide(f)
	want := SharedFailureWhy("TestActorGuard", []int{12, 13, 14})
	n := 0
	for _, h := range got.Held {
		if strings.HasPrefix(h.Why, "3 pull requests fail the same test") {
			n++
			if h.Why != want {
				t.Fatalf("held %q, want %q", h.Why, want)
			}
		}
		if strings.Contains(h.Why, "TestOther") {
			t.Fatalf("held %q: two pull requests aren't a shared cause", h.Why)
		}
	}
	if n != 1 {
		t.Fatalf("held %+v, want one shared-cause line", got.Held)
	}
	f.CIFailing = f.CIFailing[:2]
	for _, h := range Decide(f).Held {
		if strings.Contains(h.Why, "fail the same test") {
			t.Fatalf("held %q with two pull requests, want none", h.Why)
		}
	}
}

// #6458 gap 3, changed by #6659: requested changes whose builders stopped
// without pushing or commenting start no reviewer on the same head (it
// would only find no answer again): the pull request waits for a person.
func TestDecideReviewAfterNoPushTries(t *testing.T) {
	t.Parallel()
	setup := func(f *Facts) {
		f.ChangesRequested = []ChangeRequest{{PR: 9, ReviewID: "r1", ReviewAt: ago(5 * time.Hour), Task: "#3", Writer: true}}
		f.WaitingReview = []PRHead{{PR: 9, Head: "aaa", ChangesAsked: true, WaitingSince: ago(5 * time.Hour)}}
		f.Starts = []Start{
			{Role: RoleReviewer, Rule: RuleReview, PR: 9, Head: "aaa", At: ago(6 * time.Hour), CalledIn: true, Ended: true},
			{Role: RoleBuilder, Rule: RuleChanges, PR: 9, ReviewID: "r1", Task: "#3", At: ago(4 * time.Hour), CalledIn: true, Ended: true, ClaimGranted: true},
			{Role: RoleBuilder, Rule: RuleChanges, PR: 9, ReviewID: "r1", Task: "#3", At: ago(3 * time.Hour), CalledIn: true, Ended: true, ClaimGranted: true},
		}
	}
	runDecideCases(t, []decideCase{
		{
			// #6659: a reviewer on the same, unchanged commit can't change
			// the verdict: the pull request waits for a person.
			name: "two builders pushed nothing: no reviewer on the same commit, held for a person",
			edit: setup,
			want: want{held: []string{"2 builders started for #9's requested changes stopped without pushing a fix or answering the review, so it waits for a person", "no reviewer looks at the same commit again"}},
		},
		{
			name: "one builder so far: no reviewer yet, the second builder",
			edit: func(f *Facts) {
				setup(f)
				f.Starts = f.Starts[:2]
			},
			want: want{rules: []Rule{RuleChanges}},
		},
		{
			// Only a real comment by a builder answers the review: then
			// one reviewer reads it on the same commit.
			name: "a builder answered in a comment: one reviewer reads it",
			edit: func(f *Facts) {
				setup(f)
				f.ChangesRequested[0].AnsweredAt = ago(150 * time.Minute)
				f.WaitingReview[0].AnsweredAt = ago(150 * time.Minute)
			},
			want: want{rules: []Rule{RuleReview}, notHeld: []string{"waits for a person"}},
		},
	})
}

// #6575: builders that end without ever claiming anything stop the fix
// rules for that head, with a hold naming where to look.
func TestDecideUnclaimedFixStarts(t *testing.T) {
	t.Parallel()
	ci := func(f *Facts, head string, starts ...Start) {
		f.CIFailing = []CIFailure{{PR: 11, Head: head, Task: "#5"}}
		for _, s := range starts {
			s.Role, s.Rule, s.PR, s.Task = RoleBuilder, RuleCIFailing, 11, "#5"
			if s.Head == "" {
				s.Head = "ccc"
			}
			f.Starts = append(f.Starts, s)
		}
	}
	ended := func(h time.Duration) Start {
		return Start{At: ago(h), CalledIn: true, LastSeen: ago(h), Ended: true, Launcher: "worker-1"}
	}
	runDecideCases(t, []decideCase{
		{
			name: "two ended unclaimed starts: none more, the hold names the launcher",
			edit: func(f *Facts) { ci(f, "ccc", ended(3*time.Hour), ended(2*time.Hour)) },
			want: want{held: []string{"2 builders ended without claiming anything", "worker-1"}},
		},
		{
			name: "one ended unclaimed start: one more",
			edit: func(f *Facts) { ci(f, "ccc", ended(3*time.Hour)) },
			want: want{rules: []Rule{RuleCIFailing}},
		},
		{
			name: "a start refused by Mergepace doesn't count",
			edit: func(f *Facts) {
				r := ended(2 * time.Hour)
				r.HeldBy, r.HeldFile = 50, "a.go"
				ci(f, "ccc", ended(3*time.Hour), r)
			},
			want: want{held: []string{"Waiting for #50"}, notHeld: []string{"ended without claiming"}},
		},
		{
			name: "a start still running doesn't count",
			edit: func(f *Facts) {
				run := Start{At: ago(time.Minute)}
				ci(f, "ccc", ended(3*time.Hour), run)
			},
			want: want{notHeld: []string{"ended without claiming"}},
		},
		{
			name: "a new head starts fresh",
			edit: func(f *Facts) {
				ci(f, "ccc", ended(3*time.Hour), ended(2*time.Hour))
				f.CIFailing[0].Head = "new"
			},
			want: want{rules: []Rule{RuleCIFailing}},
		},
	})
}
