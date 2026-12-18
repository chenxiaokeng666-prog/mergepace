package mergerule

import "fmt"

// Expectation is what would happen to a pull request under a policy, in
// the few words the Rules page's "What this means for your open pull
// requests" shows (ui design, "Rules and settings without typing"), and
// what decided it.
type Expectation struct {
	// Text is the short answer, e.g. "Merges after a reviewer agent
	// approves" or "Waits for tests to pass".
	Text string
	// Waits: it waits for something besides an agent (tests, a person, a
	// draft being marked ready) or never merges; false when it merges now
	// or once a reviewer agent approves.
	Waits bool
	// Decided says what decided it: the matching rule's name, or
	// "Everything else".
	Decided string
	Decision
}

// Expect says what would happen to the pull request f under p, from the
// facts alone: p may be rules nobody saved yet. It reads nothing and
// never says a pull request merges when Decide wouldn't allow it.
func (p Policy) Expect(f Facts) Expectation {
	if p.WithRiskyFiles(f.RiskyFiles).needsNoTests(f) {
		f.CI = Passing // merge.needs_no_tests: it merges with no tests
	}
	e := p.expect(f)
	if e.Allowed && f.CI != Passing {
		// Allowed by a rule without a tests line, but Mergepace merges
		// only once tests pass: it merges then only when the same rule
		// still decides (a rule on failing tests may allow what the next
		// rule doesn't). Otherwise it waits for tests, then for that rule.
		green := f
		green.CI = Passing
		if g := p.Decide(green); g.Rule == e.Rule && g.Outcome == e.Outcome && g.Allowed {
			e.Text, e.Waits = "Merges once tests pass", true
		} else {
			e.Text, e.Waits = "Waits for tests to pass", true
		}
	}
	return e
}

func (p Policy) expect(f Facts) Expectation {
	d := p.Decide(f)
	e := Expectation{Decision: d, Decided: d.Name}
	switch {
	case f.Draft:
		e.Text, e.Waits = "Waits until it's marked ready for review", true
		return e
	case f.CI != Passing:
		green := f
		green.CI = Passing
		if g := p.Decide(green); g.Rule != d.Rule || g.Outcome != d.Outcome {
			e.Text, e.Waits = "Waits for tests to pass", true
			return e
		}
	}
	switch d.Outcome.Kind {
	case AgentMerges:
		e.Text = "Merges now" // Decide allows it: drafts are above
	case ReviewerAgent:
		switch n := d.Outcome.ReviewersNeeded(); {
		case d.Allowed:
			e.Text = "Approved by a reviewer agent: merges now"
		case n == 1:
			e.Text = "Merges after a reviewer agent approves"
		default:
			e.Text = fmt.Sprintf("Merges after %d reviewer agents approve", n)
		}
	case People:
		e.Waits = !d.Allowed
		who := "you"
		need := d.Outcome.PeopleNeeded()
		if need > 1 {
			who = fmt.Sprintf("%d people", need)
		}
		var rule Rule
		if d.Rule > 0 {
			rule = p.Rules[d.Rule-1]
		}
		switch {
		case d.Allowed:
			e.Text = "Approved: merges now"
		case len(rule.When.Touches) > 0 && p.Risky(f):
			e.Text = "Risky files: waits for " + who
		case rule.When.Alerts == HasAlerts:
			e.Text = "Security alert open: waits for " + who
		case need > 1:
			e.Text = "Waits for " + who + " to approve"
		default:
			e.Text = "Waits for you to approve"
		}
	default:
		e.Text, e.Waits = "Nobody merges it", true
	}
	p.checksExpect(f, &e)
	return e
}

// checksExpect changes e when merge.agent_checks (#154) holds the pull
// request back: the agent checks on its head are missing, failed or
// unreadable, so Decide refuses even once the line's approvals are in.
// Expect then never says it merges now, or once a reviewer agent
// approves, when Decide still wouldn't allow it.
func (p Policy) checksExpect(f Facts, e *Expectation) {
	if !p.AgentChecks || f.Draft || !oneOf(e.Outcome.Kind, AgentMerges, ReviewerAgent, People) || f.agentChecksNeed() == "" {
		return
	}
	// A check not run here (Skipped, #6096) isn't a failure: it waits
	// for CI on the commit, and no fix is pushed for it.
	failed := false
	for _, c := range f.AgentChecks {
		failed = failed || (!c.Passed && !c.Skipped)
	}
	e.Waits = true
	switch {
	case failed && !f.AgentChecksUnread:
		e.Text = "Agent checks failed: waits for a fix"
	case e.ChecksOnly || e.Outcome.Kind == AgentMerges:
		e.Text = "Waits for agent checks"
	default:
		// Approvals still missing too: what the line waits for first,
		// then the agent checks.
		e.Text += ", then agent checks"
	}
}
