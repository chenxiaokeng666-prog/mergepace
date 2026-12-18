package stats

import (
	"testing"

	"github.com/mergepace/mergepace/internal/mergerule"
)

var (
	agentMerges = mergerule.Outcome{Kind: mergerule.AgentMerges}
	reviewer    = mergerule.Outcome{Kind: mergerule.ReviewerAgent}
	twoPeople   = mergerule.Outcome{Kind: mergerule.People, People: 2}
	nobody      = mergerule.Outcome{Kind: mergerule.Never}
)

// phasePolicy has one line of each kind: tests, risky files, security
// alerts and a label line; "Anything else" needs a reviewer agent.
func phasePolicy() mergerule.Policy {
	return mergerule.Policy{Rules: []mergerule.Rule{
		{Name: "Tests not passing", When: mergerule.Cond{CI: mergerule.NotPassing}, Then: nobody},
		{Name: "Risky files", When: mergerule.Cond{Touches: []string{"**/auth/**"}}, Then: twoPeople},
		{Name: "Security alert open", When: mergerule.Cond{Alerts: mergerule.HasAlerts}, Then: twoPeople},
		{Name: "Hold", When: mergerule.Cond{Labels: []string{"hold"}}, Then: nobody},
		{Name: "Docs", When: mergerule.Cond{OnlyIn: []string{"docs/**"}}, Then: agentMerges},
	}, Default: reviewer}
}

// passing is an agent pull request with tests passing on its newest commit.
func passing(files ...string) mergerule.Facts {
	if len(files) == 0 {
		files = []string{"src/a.go"}
	}
	return mergerule.Facts{Number: 7, Head: "abc", Files: files, Lines: 10, CI: mergerule.Passing, CIState: "passing", ByAgent: true}
}

func TestPhase(t *testing.T) {
	p := phasePolicy()
	with := func(f mergerule.Facts, change func(*mergerule.Facts)) mergerule.Facts {
		change(&f)
		return f
	}
	failing := func(f *mergerule.Facts) { f.CI, f.CIState = mergerule.NotPassing, "failing" }
	pending := func(f *mergerule.Facts) { f.CI, f.CIState = mergerule.NotPassing, "pending" }
	none := func(f *mergerule.Facts) { f.CI, f.CIState = "", "none" }
	for name, c := range map[string]struct {
		f         mergerule.Facts
		testsSeen bool
		want      PhaseResult
	}{
		// Every phase.
		"draft":         {with(passing(), func(f *mergerule.Facts) { f.Draft = true }), true, PhaseResult{PhaseDraft, 0, LineDefault}},
		"tests running": {with(passing(), pending), true, PhaseResult{PhaseTests, 1, LineTests}},
		"tests running, never seen before": {with(passing(), pending), false,
			PhaseResult{PhaseTests, 1, LineTests}},
		"no tests yet, seen in 30 days": {with(passing(), none), true, PhaseResult{PhaseTests, 1, LineTests}},
		"no tests in 30 days":           {with(passing(), none), false, PhaseResult{PhaseNoTests, 1, LineTests}},
		"tests failed":                  {with(passing(), failing), true, PhaseResult{PhaseTestsFailed, 1, LineTests}},
		"changes asked": {with(passing(), func(f *mergerule.Facts) { f.ChangesAsked = true }), true,
			PhaseResult{PhaseChangesAsked, 0, LineDefault}},
		"ready: a reviewer agent approved": {with(passing(), func(f *mergerule.Facts) { f.Reviewers = []string{"rev"} }), true,
			PhaseResult{PhaseReady, 0, LineDefault}},
		"ready: docs merge":    {passing("docs/a.md"), true, PhaseResult{PhaseReady, 5, LineOther}},
		"review agent":         {passing(), true, PhaseResult{PhaseReviewAgent, 0, LineDefault}},
		"review people: risky": {passing("x/auth/a.go"), true, PhaseResult{PhaseReviewPeople, 2, LineRisky}},
		"review people: alert": {with(passing(), func(f *mergerule.Facts) { f.Alerts = 1 }), true,
			PhaseResult{PhaseReviewPeople, 3, LineAlert}},
		"review people: 1 of 2 approved": {with(passing("x/auth/a.go"), func(f *mergerule.Facts) { f.Approvals = 1 }), true,
			PhaseResult{PhaseReviewPeople, 2, LineRisky}},
		"ready: 2 people approved": {with(passing("x/auth/a.go"), func(f *mergerule.Facts) { f.Approvals = 2 }), true,
			PhaseResult{PhaseReady, 2, LineRisky}},
		"held: nobody merges it": {with(passing(), func(f *mergerule.Facts) { f.Labels = []string{"hold"} }), true,
			PhaseResult{PhaseHeld, 4, LineOther}},

		// The order.
		"a draft with failing tests is draft": {with(passing(), func(f *mergerule.Facts) { failing(f); f.Draft = true }), true,
			PhaseResult{PhaseDraft, 1, LineTests}},
		"a draft with changes asked is draft": {with(passing(), func(f *mergerule.Facts) { f.Draft = true; f.ChangesAsked = true }), true,
			PhaseResult{PhaseDraft, 0, LineDefault}},
		"failing tests before changes asked": {with(passing(), func(f *mergerule.Facts) { failing(f); f.ChangesAsked = true }), true,
			PhaseResult{PhaseTestsFailed, 1, LineTests}},
		"running tests before changes asked": {with(passing(), func(f *mergerule.Facts) { pending(f); f.ChangesAsked = true }), true,
			PhaseResult{PhaseTests, 1, LineTests}},
		"changes asked on one that's allowed is changes_asked": {with(passing("docs/a.md"), func(f *mergerule.Facts) { f.ChangesAsked = true }), true,
			PhaseResult{PhaseChangesAsked, 5, LineOther}},
		"changes asked before people": {with(passing("x/auth/a.go"), func(f *mergerule.Facts) { f.ChangesAsked = true }), true,
			PhaseResult{PhaseChangesAsked, 2, LineRisky}},
	} {
		d := p.Decide(c.f)
		if got := Phase(c.f, p, d, c.testsSeen); got != c.want {
			t.Errorf("%s: got %+v, want %+v (decision: %s)", name, got, c.want, d.Why)
		}
	}
}

// Facts made without CIState fall back on CI: passing, or no tests yet.
func TestPhaseWithoutCIState(t *testing.T) {
	p := mergerule.Policy{Default: agentMerges}
	f := mergerule.Facts{CI: mergerule.Passing}
	if got := Phase(f, p, p.Decide(f), false).Phase; got != PhaseReady {
		t.Errorf("passing without CIState: got %s, want ready", got)
	}
	f.CI = ""
	if got := Phase(f, p, p.Decide(f), false).Phase; got != PhaseNoTests {
		t.Errorf("no CI without CIState, none seen: got %s, want no_tests", got)
	}
	if got := Phase(f, p, p.Decide(f), true).Phase; got != PhaseTests {
		t.Errorf("no CI without CIState, tests seen: got %s, want tests", got)
	}
}

// The phase follows the decision it is given, not one it makes itself.
func TestPhaseUsesTheDecision(t *testing.T) {
	f := passing()
	p := phasePolicy()
	for name, c := range map[string]struct {
		d    mergerule.Decision
		want string
	}{
		"allowed":                             {mergerule.Decision{Outcome: twoPeople, Allowed: true}, PhaseReady},
		"reviewer agent":                      {mergerule.Decision{Outcome: mergerule.Outcome{Kind: mergerule.ReviewerAgent, Reviewers: 2}}, PhaseReviewAgent},
		"people":                              {mergerule.Decision{Outcome: twoPeople}, PhaseReviewPeople},
		"nobody":                              {mergerule.Decision{Outcome: nobody}, PhaseHeld},
		"reviewed, only agent checks missing": {mergerule.Decision{Outcome: mergerule.Outcome{Kind: mergerule.ReviewerAgent}, ChecksOnly: true}, PhaseHeld},
		"approved, only agent checks missing": {mergerule.Decision{Outcome: twoPeople, ChecksOnly: true}, PhaseHeld},
		"agent, not yet":                      {mergerule.Decision{Outcome: agentMerges}, PhaseHeld},
		"unknown outcome":                     {mergerule.Decision{Outcome: mergerule.Outcome{Kind: "later"}}, PhaseHeld},
	} {
		if got := Phase(f, p, c.d, true).Phase; got != c.want {
			t.Errorf("%s: got %s, want %s", name, got, c.want)
		}
	}
}

// Each kind of deciding line, and a line with several conditions.
func TestPhaseLineKind(t *testing.T) {
	p := mergerule.Policy{Rules: []mergerule.Rule{
		{When: mergerule.Cond{Touches: []string{"a/**"}, Alerts: mergerule.HasAlerts, CI: mergerule.NotPassing}},
		{When: mergerule.Cond{Alerts: mergerule.NoAlerts, CI: mergerule.Passing}},
		{When: mergerule.Cond{CI: mergerule.Passing}},
		{When: mergerule.Cond{MaxLines: 10, OpenedBy: mergerule.ByAgent}},
		{When: mergerule.Cond{OnlyIn: []string{"docs/**"}}},
	}, Default: agentMerges}
	for n, want := range map[int]string{0: LineDefault, 1: LineRisky, 2: LineAlert, 3: LineTests, 4: LineOther, 5: LineOther, 6: LineOther, -1: LineOther} {
		got := Phase(passing(), p, mergerule.Decision{Rule: n, Outcome: agentMerges, Allowed: true}, true)
		if got.Line != n || got.LineKind != want {
			t.Errorf("line %d: got %d %s, want %s", n, got.Line, got.LineKind, want)
		}
	}
}

// Same input, same answer, and the input isn't changed.
func TestPhaseIsPure(t *testing.T) {
	p := phasePolicy()
	f := passing("x/auth/a.go")
	d := p.Decide(f)
	first := Phase(f, p, d, true)
	for range 100 {
		if got := Phase(f, p, d, true); got != first {
			t.Fatalf("got %+v, then %+v", first, got)
		}
	}
	if f.Files[0] != "x/auth/a.go" || p.Rules[1].When.Touches[0] != "**/auth/**" {
		t.Error("Phase changed its input")
	}
}
