package dispatch

import (
	"strings"
	"testing"
)

func reasonOf(t *testing.T, f Facts, rule Rule) string {
	t.Helper()
	for _, s := range Decide(f).Starts {
		if s.Rule == rule {
			return s.Reason
		}
	}
	t.Fatalf("no %s start", rule)
	return ""
}

func TestCIFailingProbablyFlaky(t *testing.T) {
	t.Parallel()
	known := []FlakyKnown{{Job: "test", Tests: []string{"TestA", "TestB"}}, {Job: "lint"}}
	tests := []struct {
		name   string
		failed []FailedJob
		known  []FlakyKnown
		want   string // substring of the reason; "" means no flaky note
	}{
		{"test flaky on main", []FailedJob{{Name: "test", Tests: []string{"TestA"}}}, known, "probably flaky: TestA"},
		{"job only, no test names", []FailedJob{{Name: "lint"}}, known, "lint failed and then passed on one commit of main in the last 7 days (matched by job only)"},
		{"another test too", []FailedJob{{Name: "test", Tests: []string{"TestA", "TestC"}}}, known, ""},
		{"another job too", []FailedJob{{Name: "lint"}, {Name: "build"}}, known, ""},
		{"failures not all known", nil, known, ""},
		{"nothing flaky", []FailedJob{{Name: "test", Tests: []string{"TestA"}}}, nil, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := base()
			f.Flaky = tc.known
			f.CIFailing = []CIFailure{{PR: 10, Head: "ccc", Task: "#4", Failed: tc.failed}}
			got := reasonOf(t, f, RuleCIFailing)
			if tc.want == "" {
				if strings.Contains(got, "flaky") {
					t.Fatalf("reason %q must not say flaky", got)
				}
				return
			}
			if !strings.Contains(got, tc.want) {
				t.Fatalf("reason %q lacks %q", got, tc.want)
			}
		})
	}
}

func TestCIFailingFlakyStillOncePerHead(t *testing.T) {
	t.Parallel()
	f := base()
	f.Flaky = []FlakyKnown{{Job: "lint"}}
	f.CIFailing = []CIFailure{{PR: 10, Head: "ccc", Task: "#4", Failed: []FailedJob{{Name: "lint"}}}}
	f.Starts = []Start{{Role: RoleBuilder, Rule: RuleCIFailing, PR: 10, Head: "ccc", Task: "#4", At: ago(40 * 60e9), CalledIn: true, LastSeen: ago(30 * 60e9), ClaimGranted: true}}
	for i := 0; i < CIFailingTries-1; i++ {
		f.Starts = append(f.Starts, f.Starts[0])
	}
	for _, s := range Decide(f).Starts {
		if s.Rule == RuleCIFailing {
			t.Fatalf("a head tried %d times got another start", CIFailingTries)
		}
	}
}

func TestFixMainFlakyBefore(t *testing.T) {
	t.Parallel()
	known := []FlakyKnown{{Job: "test", Tests: []string{"TestA"}}, {Job: "lint"}}
	tests := []struct {
		name   string
		failed []FailedJob
		want   string
	}{
		{"test", []FailedJob{{Name: "test", Tests: []string{"TestA", "TestZ"}}}, "This test was flaky before: TestA. Make it reliable, don't just retry it."},
		{"job only", []FailedJob{{Name: "lint"}}, "This job was flaky before: lint (matched by job only). Make it reliable"},
		{"other test", []FailedJob{{Name: "test", Tests: []string{"TestZ"}}}, ""},
		{"not read", nil, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := base()
			f.MainRed = true
			f.Flaky = known
			f.MainFailed = tc.failed
			got := reasonOf(t, f, RuleFixMain)
			if (tc.want == "") != !strings.Contains(got, "flaky") || !strings.Contains(got, tc.want) {
				t.Fatalf("reason %q, want %q", got, tc.want)
			}
		})
	}
}
