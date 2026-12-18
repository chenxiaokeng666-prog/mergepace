package mergerule

import "testing"

func TestExpect(t *testing.T) {
	// The older low_risk set by name: Default() is only_docs since #137, and
	// low_risk keeps its line names, with "CI not green" moved first.
	low, _ := Preset("low_risk")
	def := Default()
	green, _ := Preset("agents_green")
	people, _ := Preset("people_only")
	two := Policy{Default: Outcome{Kind: People, People: 2}}
	reviewers := Policy{Default: Outcome{Kind: ReviewerAgent, Reviewers: 2}}
	small := Facts{Files: []string{"internal/x.go"}, Lines: 20, CI: Passing}
	docs := Facts{Files: []string{"docs/a.md"}, Lines: 5, CI: Passing}
	risky := Facts{Files: []string{"internal/store/migrations/9.sql"}, Lines: 5, CI: Passing}
	failing := small
	failing.CI = NotPassing
	draft := small
	draft.Draft = true
	alerts := small
	alerts.Alerts = 1
	approved := small
	approved.Reviewers = []string{"rev"}
	byPerson := small
	byPerson.Approvals = 1
	checksOn := func(o Outcome) Policy { return Policy{Default: o, AgentChecks: true} }
	passed := small
	passed.AgentChecks = []AgentCheck{{Name: "tests", Passed: true}}
	unread := small
	unread.AgentChecksUnread = true
	approvedFailed := approved
	approvedFailed.AgentChecks = []AgentCheck{{Name: "vet", Passed: true}, {Name: "tests"}}
	// A check not run here while CI hasn't passed yet waits for CI, not
	// for a fix (#6110).
	approvedSkipped := approved
	approvedSkipped.CI = ""
	approvedSkipped.AgentChecks = []AgentCheck{{Name: "vet", Passed: true}, {Name: "tests", Skipped: true}}
	approvedSkippedFailed := approvedSkipped
	approvedSkippedFailed.AgentChecks = []AgentCheck{{Name: "vet"}, {Name: "tests", Skipped: true}}
	for _, c := range []struct {
		name    string
		p       Policy
		f       Facts
		text    string
		waits   bool
		decided string
	}{
		{"small change", low, small, "Merges after a reviewer agent approves", false, "Small change"},
		{"reviewer approved", low, approved, "Approved by a reviewer agent: merges now", false, "Small change"},
		{"docs", low, docs, "Merges now", false, "Small docs or tests"},
		{"tests failing", low, failing, "Waits for tests to pass", true, "CI not green"},
		{"draft", low, draft, "Waits until it's marked ready for review", true, "Small change"},
		{"risky, 2 people", low, risky, "Risky files: waits for 2 people", true, "Sensitive files"},
		{"default, small change", def, small, "Merges after a reviewer agent approves", false, "Everything else"},
		{"default, docs", def, docs, "Merges now", false, "Docs"},
		{"default, risky", def, risky, "Risky files: waits for you", true, "Risky files"},
		{"default, tests failing", def, failing, "Waits for tests to pass", true, "Tests not passing"},
		{"risky, 1 person", green, risky, "Risky files: waits for you", true, "Sensitive files"},
		{"alert", green, alerts, "Security alert open: waits for you", true, "Security alerts open"},
		{"people only", people, small, "Waits for you to approve", true, "Everything else"},
		{"people only, approved", people, byPerson, "Approved: merges now", false, "Everything else"},
		{"two people", two, small, "Waits for 2 people to approve", true, "Everything else"},
		{"two reviewers", reviewers, small, "Merges after 2 reviewer agents approve", false, "Everything else"},
		{"never", Policy{Default: Outcome{Kind: Never}}, small, "Nobody merges it", true, "Everything else"},
		// Failing tests that change nothing about the outcome don't wait on them.
		{"never, failing", Policy{Default: Outcome{Kind: Never}}, failing, "Nobody merges it", true, "Everything else"},
		// Allowed by a rule without a tests line: Mergepace merges once
		// tests pass.
		{"agent merges, failing", Policy{Default: Outcome{Kind: AgentMerges}}, failing, "Merges once tests pass", true, "Everything else"},
		// Allowed only while tests fail: once they pass, another rule
		// decides, so it doesn't merge once tests pass.
		{"allowed only while failing", Policy{Rules: []Rule{{Name: "Failing", When: Cond{CI: NotPassing}, Then: Outcome{Kind: AgentMerges}}}, Default: Outcome{Kind: People, People: 1}},
			failing, "Waits for tests to pass", true, "Failing"},
		// merge.agent_checks (#154): never "merges now" (or once a
		// reviewer agent approves) while agent checks are missing or
		// failed.
		{"agent checks missing", checksOn(Outcome{Kind: AgentMerges}), small, "Waits for agent checks", true, "Everything else"},
		{"agent checks unreadable", checksOn(Outcome{Kind: AgentMerges}), unread, "Waits for agent checks", true, "Everything else"},
		{"agent checks passed", checksOn(Outcome{Kind: AgentMerges}), passed, "Merges now", false, "Everything else"},
		{"approved, agent check failed", checksOn(Outcome{Kind: ReviewerAgent, Reviewers: 1}), approvedFailed, "Agent checks failed: waits for a fix", true, "Everything else"},
		{"approved, agent check not run here", checksOn(Outcome{Kind: ReviewerAgent, Reviewers: 1}), approvedSkipped, "Waits for agent checks", true, "Everything else"},
		{"approved, not run here and failed", checksOn(Outcome{Kind: ReviewerAgent, Reviewers: 1}), approvedSkippedFailed, "Agent checks failed: waits for a fix", true, "Everything else"},
		{"approved, agent checks missing", checksOn(Outcome{Kind: ReviewerAgent, Reviewers: 1}), approved, "Waits for agent checks", true, "Everything else"},
		{"not approved, agent checks missing", checksOn(Outcome{Kind: ReviewerAgent, Reviewers: 1}), small, "Merges after a reviewer agent approves, then agent checks", true, "Everything else"},
		{"person approved, agent checks missing", checksOn(Outcome{Kind: People, People: 1}), byPerson, "Waits for agent checks", true, "Everything else"},
		{"people, agent checks missing", checksOn(Outcome{Kind: People, People: 1}), small, "Waits for you to approve, then agent checks", true, "Everything else"},
		{"agent checks, draft", checksOn(Outcome{Kind: AgentMerges}), draft, "Waits until it's marked ready for review", true, "Everything else"},
		// A cut-short file list is risky (fail closed).
		{"partial", green, Facts{Files: []string{"a.go"}, Partial: true, CI: Passing}, "Risky files: waits for you", true, "Sensitive files"},
	} {
		e := c.p.Expect(c.f)
		if e.Text != c.text || e.Waits != c.waits || e.Decided != c.decided {
			t.Errorf("%s: got %q waits=%v by %q, want %q waits=%v by %q", c.name, e.Text, e.Waits, e.Decided, c.text, c.waits, c.decided)
		}
		if d := c.p.Decide(c.f); e.Allowed != d.Allowed || e.Outcome != d.Outcome {
			t.Errorf("%s: Expect's decision %+v differs from Decide's %+v", c.name, e.Decision, d)
		}
	}
}
