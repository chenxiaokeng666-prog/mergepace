package stats

import "github.com/mergepace/mergepace/internal/mergerule"

// Kinds of deciding line (design, "The deciding line"): the second word
// after the line number in a pr_phase Detail.
const (
	LineDefault = "default" // "Anything else" (question 2)
	LineRisky   = "risky"   // a line with "touches"
	LineAlert   = "alert"   // a line with "alerts"
	LineTests   = "tests"   // a line with "ci"
	LineOther   = "other"   // any other line
)

// The states of mergerule.Facts.CIState: tests on the newest commit. The
// web package checks them against the code host's check states.
const (
	CIPassing = "passing"
	CIFailing = "failing"
	CIPending = "pending"
	CINone    = "none"
)

// PhaseResult is what an open pull request is waiting on, and the line that
// decided it.
type PhaseResult struct {
	Phase    string // one of the Phase… constants
	Line     int    // the deciding line's number, 0 for "Anything else"
	LineKind string // one of the Line… constants
}

// Phase says what an open pull request is waiting on right now (design, "The
// phase of an open pull request"), from the facts Mergepace already has and
// the decision p made for them (d = p.Decide(f)). testsSeen says the
// repository had test results on a pull request in the last 30 days: it
// tells "tests" (still to come) from "no_tests".
//
// The phases are checked in the design's order: draft, tests, no_tests,
// tests_failed, changes_asked, ready, review_agent, review_people, held. It
// reads nothing and keeps nothing: the same input gives the same answer.
func Phase(f mergerule.Facts, p mergerule.Policy, d mergerule.Decision, testsSeen bool) PhaseResult {
	return PhaseResult{Phase: phaseOf(f, d, testsSeen), Line: d.Rule, LineKind: lineKind(p, d.Rule)}
}

func phaseOf(f mergerule.Facts, d mergerule.Decision, testsSeen bool) string {
	ci := f.CIState
	if ci == "" {
		// Facts made without CIState: CI is passing or there are no checks
		// yet (Facts.CI's "" and not_passing can't tell failed from running).
		ci = CINone
		if f.CI == mergerule.Passing {
			ci = CIPassing
		}
	}
	switch {
	case f.Draft:
		return PhaseDraft
	case ci == CIPending, ci == CINone && testsSeen:
		return PhaseTests
	case ci == CINone:
		return PhaseNoTests
	case ci == CIFailing:
		return PhaseTestsFailed
	case f.ChangesAsked:
		return PhaseChangesAsked
	case d.Allowed:
		return PhaseReady
	case d.ChecksOnly:
		// Reviews are in; only the agent checks are missing (#154).
		return PhaseHeld
	case d.Outcome.Kind == mergerule.ReviewerAgent:
		return PhaseReviewAgent
	case d.Outcome.Kind == mergerule.People:
		return PhaseReviewPeople
	}
	return PhaseHeld
}

// lineKind is the kind of p's line n (1-based), 0 being "Anything else". A
// line with more than one of these conditions takes the first of touches,
// alerts and ci. A number p doesn't have is "other".
func lineKind(p mergerule.Policy, n int) string {
	switch {
	case n == 0:
		return LineDefault
	case n < 0 || n > len(p.Rules):
		return LineOther
	}
	c := p.Rules[n-1].When
	switch {
	case len(c.Touches) > 0:
		return LineRisky
	case c.Alerts != mergerule.Any:
		return LineAlert
	case c.CI != mergerule.Any:
		return LineTests
	}
	return LineOther
}
