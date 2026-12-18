package mergerule

import (
	"strings"
	"testing"
)

// #2993: a setup change Mergepace opened (its mergepace/ branch) is never
// merged by the agent rules: at least 1 person approves it, and a
// stricter outcome the rules ask for stays.
func TestDecideSetupChangeNeedsAPerson(t *testing.T) {
	t.Parallel()
	agent := Policy{Default: Outcome{Kind: AgentMerges}}
	f := Facts{Files: []string{".claude/settings.json", ".claude/hooks/mergepace-usage.sh"}, CI: Passing, ByAgent: true, Setup: true}
	d := agent.Decide(f)
	if d.Allowed || d.Outcome != (Outcome{Kind: People, People: 1}) || !strings.Contains(d.Why, "Mergepace opened this pull request to change the setup") {
		t.Fatalf("agent rules, setup change: %+v", d)
	}
	f.Approvals = 1
	if d := agent.Decide(f); !d.Allowed {
		t.Fatalf("approved by a person: %+v", d)
	}
	// Without the mark the same rules let the agent merge it: the mark is
	// what holds it.
	f.Approvals, f.Setup = 0, false
	if d := agent.Decide(f); !d.Allowed {
		t.Fatalf("not a setup change: %+v", d)
	}
	// A reviewer agent's approval is not a person's.
	rev := Policy{Default: Outcome{Kind: ReviewerAgent}}
	f = Facts{Files: []string{"a.go"}, CI: Passing, Setup: true, Reviewers: []string{"rev"}}
	if d := rev.Decide(f); d.Allowed || d.Outcome.Kind != People {
		t.Fatalf("reviewer rules, setup change: %+v", d)
	}
	// Stricter rules stay as they are.
	for _, o := range []Outcome{{Kind: People, People: 2}, {Kind: Never}} {
		p := Policy{Default: o}
		if d := p.Decide(Facts{Files: []string{"a.go"}, CI: Passing, Setup: true, Approvals: 1}); d.Allowed || d.Outcome != o {
			t.Fatalf("%+v rules, setup change: %+v", o, d)
		}
	}
	// In a chain, every set sees it.
	cd := DecideChain([]Set{{Level: "this server's minimum", Policy: agent, Facts: Facts{Files: []string{"a.go"}, CI: Passing, Setup: true}}})
	if cd.Allowed {
		t.Fatalf("chain: %+v", cd)
	}
}

func TestSetupBranch(t *testing.T) {
	t.Parallel()
	for ref, want := range map[string]bool{
		"mergepace/usage-report": true,
		"mergepace/":             false,
		"claude/mergepace/x":     false,
		"Mergepace/x":            false,
		"feat/1-x":               false,
	} {
		if got := SetupBranch(ref); got != want {
			t.Errorf("SetupBranch(%q) = %v, want %v", ref, got, want)
		}
	}
}
