package route

import "testing"

func TestNotMine(t *testing.T) {
	t.Parallel()
	set := func(n ...string) map[string]bool {
		m := map[string]bool{}
		for _, s := range n {
			m[s] = true
		}
		return m
	}
	three := map[string]int{"A": 3, "B": 5}
	tests := []struct {
		name string
		f    NotMineFacts
		want NotMineReason
	}{
		{"main broken", NotMineFacts{FailedTests: []string{"A", "B"}, MainRead: true, MainFailing: set("A", "B", "C")}, NotMineMainBroken},
		{"shared", NotMineFacts{FailedTests: []string{"A", "B"}, OthersRead: true, OtherPRs: three}, NotMineShared},
		{"flaky", NotMineFacts{FailedTests: []string{"A"}, FlakyRead: true, Flaky: set("A")}, NotMineFlaky},
		{"unfinished", NotMineFacts{Unfinished: true}, NotMineUnfinished},
		{"mixed main: one not covered", NotMineFacts{FailedTests: []string{"A", "B"}, MainRead: true, MainFailing: set("A")}, NotMineNone},
		{"mixed shared", NotMineFacts{FailedTests: []string{"A", "Z"}, OthersRead: true, OtherPRs: three}, NotMineNone},
		{"two other PRs is not enough", NotMineFacts{FailedTests: []string{"A"}, OthersRead: true, OtherPRs: map[string]int{"A": 2}}, NotMineNone},
		{"two needed, two others", NotMineFacts{FailedTests: []string{"A"}, OthersRead: true, OtherPRs: map[string]int{"A": 2}, OtherPRsNeeded: 2}, NotMineShared},
		{"five needed, three others", NotMineFacts{FailedTests: []string{"A"}, OthersRead: true, OtherPRs: three, OtherPRsNeeded: 5}, NotMineNone},
		{"five needed, five others", NotMineFacts{FailedTests: []string{"A"}, OthersRead: true, OtherPRs: map[string]int{"A": 5}, OtherPRsNeeded: 5}, NotMineShared},
		{"zero needed is three", NotMineFacts{FailedTests: []string{"A"}, OthersRead: true, OtherPRs: map[string]int{"A": 2}, OtherPRsNeeded: 0}, NotMineNone},
		{"one needed is three", NotMineFacts{FailedTests: []string{"A"}, OthersRead: true, OtherPRs: map[string]int{"A": 1}, OtherPRsNeeded: 1}, NotMineNone},
		{"mixed flaky", NotMineFacts{FailedTests: []string{"A", "Z"}, FlakyRead: true, Flaky: set("A")}, NotMineNone},
		{"no test names", NotMineFacts{MainRead: true, OthersRead: true, FlakyRead: true}, NotMineNone},
		{"empty test name", NotMineFacts{FailedTests: []string{""}, MainRead: true, MainFailing: set("")}, NotMineNone},
		{"main unread", NotMineFacts{FailedTests: []string{"A"}, MainFailing: set("A")}, NotMineNone},
		{"others unread", NotMineFacts{FailedTests: []string{"A"}, OtherPRs: three}, NotMineNone},
		{"flaky unread", NotMineFacts{FailedTests: []string{"A"}, Flaky: set("A")}, NotMineNone},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := NotMine(tc.f); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
