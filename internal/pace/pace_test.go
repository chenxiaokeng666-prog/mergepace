package pace

import (
	"strings"
	"testing"
)

func TestNext(t *testing.T) {
	l := Limits{TargetMergeHours: 2, Min: 1, Max: 8}
	cases := []struct {
		name    string
		current int
		s       Signals
		want    int
	}{
		{"on time adds one", 3, Signals{MergeHours: 1.5, OpenPulls: 4, Runners: 2}, 4},
		{"never above max", 8, Signals{MergeHours: 1, Runners: 2}, 8},
		{"slow halves", 6, Signals{MergeHours: 5, Runners: 2}, 3},
		{"never below min", 1, Signals{MergeHours: 9, Runners: 2}, 1},
		{"red main holds", 4, Signals{MergeHours: 1, MainRed: true, Runners: 2}, 4},
		{"long CI queue removes one", 5, Signals{MergeHours: 1, CIQueue: 9, Runners: 2}, 4},
		{"slightly slow holds", 5, Signals{MergeHours: 3, Runners: 2}, 5},
		{"backlog holds", 2, Signals{MergeHours: 1, OpenPulls: 7, Runners: 2}, 2},
		{"unreviewed pulls don't hold builders", 2, Signals{MergeHours: 1, OpenPulls: 7, Unreviewed: 4, Runners: 2}, 3},
		{"merge backlog still holds", 2, Signals{MergeHours: 1, OpenPulls: 9, Unreviewed: 2, Runners: 2}, 2},
		{"unknown runners ignores the queue", 3, Signals{MergeHours: 1, CIQueue: 50}, 4},
	}
	for _, c := range cases {
		got := Next(c.current, c.s, l)
		if got.Agents != c.want {
			t.Errorf("%s: got %d (%s), want %d", c.name, got.Agents, got.Reason, c.want)
		}
		if got.Reason == "" {
			t.Errorf("%s: empty reason", c.name)
		}
		// A sentence about the team, ready to follow other words.
		if r := got.Reason; !strings.Contains(r, ", so ") || strings.HasSuffix(r, ".") || strings.ToLower(r[:1]) != r[:1] || strings.Contains(r, ": ") {
			t.Errorf("%s: reason %q isn't a plain sentence", c.name, r)
		}
	}
}

func TestReasonOnTime(t *testing.T) {
	got := Next(1, Signals{MergeHours: 1}, Limits{TargetMergeHours: 2, Min: 1, Max: 4}).Reason
	if want := "pull requests are merging on time, so one more agent can work"; got != want {
		t.Fatalf("reason %q, want %q", got, want)
	}
}

// While no reviewer can be started for the pull requests waiting for one,
// a reason that lets one more agent work isn't said (#3145); the others
// stay.
func TestWithoutReviewer(t *testing.T) {
	t.Parallel()
	l := Limits{TargetMergeHours: 2, Min: 1, Max: 8}
	onTime := Next(0, Signals{MergeHours: 1, OpenPulls: 8, Unreviewed: 8}, l).Reason
	waiting := Next(1, Signals{MergeHours: 1, OpenPulls: 8, Unreviewed: 8}, l).Reason
	red := Next(2, Signals{MainRed: true}, l).Reason
	for _, r := range []string{onTime, waiting} {
		if !strings.HasSuffix(r, oneMore) {
			t.Fatalf("%q: not a one-more reason", r)
		}
		if got := WithoutReviewer(r); got != NoReviewerReason {
			t.Errorf("WithoutReviewer(%q) = %q", r, got)
		}
	}
	if got := WithoutReviewer(red); got != red {
		t.Errorf("WithoutReviewer(%q) = %q, want it kept", red, got)
	}
	if strings.Contains(NoReviewerReason, "more agent can work") {
		t.Errorf("%q says another agent can work", NoReviewerReason)
	}
}

// At the most agents the repository allows, "one more agent can work" is
// not said (#3603): AtMost spots it.
func TestAtMost(t *testing.T) {
	t.Parallel()
	l := Limits{TargetMergeHours: 2, Min: 1, Max: 2}
	d := Next(2, Signals{MergeHours: 1}, l)
	if !AtMost(d, 2, l) {
		t.Errorf("at the cap with a one-more reason: AtMost false for %+v", d)
	}
	d = Next(1, Signals{MergeHours: 1}, l)
	if AtMost(d, 1, l) {
		t.Errorf("below the cap: AtMost true for %+v", d)
	}
	d = Next(2, Signals{MergeHours: 3}, l)
	if AtMost(d, 2, l) {
		t.Errorf("a slow pace holds it, not the cap: AtMost true for %+v", d)
	}
}

func TestOpenLimitOf(t *testing.T) {
	t.Parallel()
	l := Limits{Min: 2, Max: 4}
	for _, tc := range []struct {
		name    string
		s       Signals
		limit   int
		reached bool
	}{
		{"unknown: 3 times the most agents", Signals{OpenPulls: 11}, 12, false},
		{"unknown, reached", Signals{OpenPulls: 12}, 12, true},
		{"too few merges to know", Signals{Merges: MinMerges - 1, OpenPulls: 12}, 12, true},
		{"merges a week: 168 is 1 an hour, 2 hours", Signals{Merges: 168, OpenPulls: 1}, 2, false},
		{"merges a week: 840 is 5 an hour", Signals{Merges: 840, OpenPulls: 10}, 10, true},
		{"never under 2", Signals{Merges: 20, OpenPulls: 2}, 2, true},
		{"the ceiling wins", Signals{Merges: 840, Merge: &MergeCeiling{PerHour: 12}, OpenPulls: 23}, 24, false},
		// Pull requests waiting for a reviewer count: the limit reads OpenPulls.
		{"unreviewed count", Signals{OpenPulls: 12, Unreviewed: 12}, 12, true},
	} {
		o := OpenLimitOf(tc.s, l)
		if o.Limit != tc.limit || o.Reached() != tc.reached {
			t.Errorf("%s: limit %d reached %v, want %d and %v", tc.name, o.Limit, o.Reached(), tc.limit, tc.reached)
		}
	}
	if got := (OpenLimit{Limit: 4, PerHour: 2, Open: 30}).Hold(); got != "Landing is the limit: 30 pull requests open, about 4 can merge in 2 hours. New work waits until fewer are open." {
		t.Errorf("hold %q", got)
	}
}

// #6458: the merge time counts only merged pull requests, so an old open
// one must not leave "merging on time" standing; the number still rises.
func TestNextNamesAStall(t *testing.T) {
	t.Parallel()
	l := Limits{TargetMergeHours: 2, Min: 1, Max: 10}
	d := Next(0, Signals{MergeHours: 0.7, OpenPulls: 13, Unreviewed: 13, OldestOpenHours: 16.2}, l)
	if d.Agents != 1 || d.Reason != "the pull requests that merge do so on time, but the oldest open one has waited 16 hours, so one more agent can work" {
		t.Fatalf("Next = %+v, want one more agent and the stall named", d)
	}
	if !Raises(d.Reason) {
		t.Fatalf("%q isn't a raise", d.Reason)
	}
	if d := Next(0, Signals{MergeHours: 0.7, OpenPulls: 1, Unreviewed: 1, OldestOpenHours: 5}, l); !strings.Contains(d.Reason, "merging on time") {
		t.Fatalf("Next = %+v, want on time under %d times the target", d, StalledFactor)
	}
}
