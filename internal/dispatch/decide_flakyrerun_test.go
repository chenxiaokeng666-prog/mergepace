package dispatch

import (
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

const flakyHead = "cccccccccccc0123456789"

// flakyRerunEvent is the event a builder's flaky report records once
// Mergepace asked for the re-run (#6561).
func flakyRerunEvent(pr int, head string, at time.Time) events.Event {
	return events.Event{At: at, Repo: "acme/app", Kind: events.PRFlakyRerun, PR: pr, Agent: "octo/builder-1", Detail: events.FlakyRerunDetail(head, "TestRace")}
}

func TestDecideFlakyRerun(t *testing.T) {
	t.Parallel()
	failing := func(f *Facts) {
		f.LastMerge = ago(7 * time.Hour) // the base hasn't moved since the tries
		f.CIFailing = []CIFailure{{PR: 11, Head: flakyHead, Task: "#5"}}
		// The builder that reported the flake was the first try.
		f.Starts = []Start{{Role: RoleBuilder, Rule: RuleCIFailing, PR: 11, Head: flakyHead, Task: "#5", At: ago(time.Hour), ClaimGranted: true}}
	}
	runDecideCases(t, []decideCase{
		{
			name: "no builder while the re-run of a flaky report runs",
			edit: func(f *Facts) {
				failing(f)
				f.ReviewEvents = []events.Event{flakyRerunEvent(11, flakyHead, ago(5*time.Minute))}
			},
			want: want{held: []string{"#11's builder reported a flaky test (TestRace)", "runs its failed jobs again once"}},
		},
		{
			name: "a failure before the re-run was asked for doesn't end it",
			edit: func(f *Facts) {
				failing(f)
				f.ReviewEvents = []events.Event{flakyRerunEvent(11, flakyHead, ago(5*time.Minute))}
				f.CIFailedAt = map[int]time.Time{11: ago(6 * time.Minute)}
			},
			want: want{held: []string{"runs its failed jobs again once"}},
		},
		{
			name: "the re-run failing too starts a builder as usual",
			edit: func(f *Facts) {
				failing(f)
				f.ReviewEvents = []events.Event{flakyRerunEvent(11, flakyHead, ago(30*time.Minute))}
				f.CIFailedAt = map[int]time.Time{11: ago(time.Minute)}
			},
			want: want{rules: []Rule{RuleCIFailing}},
		},
		{
			// Two tries before the report would end rule 6 for the head;
			// after the re-run failed, only the tries since count.
			name: "the tries before the re-run don't count after it failed",
			edit: func(f *Facts) {
				failing(f)
				f.Starts = append(f.Starts, Start{Role: RoleBuilder, Rule: RuleCIFailing, PR: 11, Head: flakyHead, Task: "#5", At: ago(3 * time.Hour), ClaimGranted: true})
				f.ReviewEvents = []events.Event{flakyRerunEvent(11, flakyHead, ago(30*time.Minute))}
				f.CIFailedAt = map[int]time.Time{11: ago(time.Minute)}
			},
			want: want{rules: []Rule{RuleCIFailing}},
		},
		{
			name: "after the re-run failed, two more tries at most",
			edit: func(f *Facts) {
				failing(f)
				f.ReviewEvents = []events.Event{flakyRerunEvent(11, flakyHead, ago(50*time.Minute))}
				f.CIFailedAt = map[int]time.Time{11: ago(40 * time.Minute)}
				f.Starts = append(f.Starts,
					Start{Role: RoleBuilder, Rule: RuleCIFailing, PR: 11, Head: flakyHead, Task: "#5", At: ago(30 * time.Minute), ClaimGranted: true},
					Start{Role: RoleBuilder, Rule: RuleCIFailing, PR: 11, Head: flakyHead, Task: "#5", At: ago(10 * time.Minute), ClaimGranted: true})
			},
			want: want{none: true},
		},
		{
			name: "a re-run with no result after the wait starts a builder",
			edit: func(f *Facts) {
				failing(f)
				f.ReviewEvents = []events.Event{flakyRerunEvent(11, flakyHead, ago(FlakyRerunWait))}
			},
			want: want{rules: []Rule{RuleCIFailing}},
		},
		{
			name: "a re-run of an older head doesn't hold the new one",
			edit: func(f *Facts) {
				failing(f)
				f.ReviewEvents = []events.Event{flakyRerunEvent(11, "ddddddddddddd", ago(5*time.Minute))}
			},
			want: want{rules: []Rule{RuleCIFailing}},
		},
		{
			name: "another pull request's re-run doesn't hold this one",
			edit: func(f *Facts) {
				failing(f)
				f.ReviewEvents = []events.Event{flakyRerunEvent(12, flakyHead, ago(5*time.Minute))}
			},
			want: want{rules: []Rule{RuleCIFailing}},
		},
	})
}

// The builder started after the re-run failed is told so, and the decision
// wakes when the wait for a re-run ends.
func TestDecideFlakyRerunTextAndWake(t *testing.T) {
	t.Parallel()
	f := base()
	f.CIFailing = []CIFailure{{PR: 11, Head: flakyHead, Task: "#5"}}
	f.ReviewEvents = []events.Event{flakyRerunEvent(11, flakyHead, ago(30*time.Minute))}
	f.CIFailedAt = map[int]time.Time{11: ago(time.Minute)}
	got := Decide(f)
	if len(got.Starts) != 1 || !strings.Contains(got.Starts[0].Reason, FlakyRerunFailedNote) {
		t.Fatalf("starts %+v: want one whose text says the re-run failed too", got.Starts)
	}
	if strings.Contains(got.Starts[0].Reason, "TestRace") {
		t.Fatalf("start text %q carries the reported test: another run's words aren't instructions", got.Starts[0].Reason)
	}

	f.CIFailedAt = nil
	got = Decide(f)
	if len(got.Starts) != 0 {
		t.Fatalf("started %+v while the re-run runs", got.Starts)
	}
	if want := ago(30 * time.Minute).Add(FlakyRerunWait); !got.WakeAt.Equal(want) {
		t.Fatalf("WakeAt %v, want %v (when the wait for the re-run ends)", got.WakeAt, want)
	}
}

func TestCIFailedSince(t *testing.T) {
	t.Parallel()
	got := CIFailedSince([]events.Event{
		{At: ago(time.Minute), Kind: events.CIFailed, PR: 11},
		{At: ago(time.Hour), Kind: events.CIFailed, PR: 11},
		{At: ago(2 * time.Minute), Kind: events.CIPassed, PR: 12},
		{At: ago(3 * time.Minute), Kind: events.CIFailed},
	})
	if len(got) != 1 || !got[11].Equal(ago(time.Minute)) {
		t.Fatalf("got %v", got)
	}
}
