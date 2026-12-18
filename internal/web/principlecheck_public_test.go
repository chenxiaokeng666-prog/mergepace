package web

import (
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/agentrules"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/mergerule"
	"github.com/mergepace/mergepace/internal/principles"
)

func orgRule(title, result string) principleResult {
	return principleResult{
		Rule:   agentrules.Rule{Title: title, Principle: agentrules.Principle{ID: "org:p1", CheckedBy: agentrules.ByRule, WhenFails: agentrules.BlockMerge}, From: agentrules.From{Level: agentrules.LevelOrganization, Name: "fabrikam"}},
		Result: principles.Result{Outcome: principles.Outcome(result), Reason: "secret reason"},
	}
}

// On a public repository, organization and project principles show only
// as a count per level, with no titles or reasons; the repository's own
// show as on any other. A private one shows them all.
func TestPrinciplesPublicShowCounts(t *testing.T) {
	t.Parallel()
	own := principleResult{Rule: agentrules.Rule{Title: "Small pull requests", Principle: agentrules.Principle{ID: "repo:p1", CheckedBy: agentrules.ByRule, WhenFails: agentrules.Warn},
		From: agentrules.From{Level: agentrules.LevelRepository}}, Result: principles.Result{Outcome: principles.Pass}}
	lines := []principleResult{orgRule("Hidden one", "pass"), own, orgRule("Hidden two", "fail"), orgRule("Hidden three", "not_touched")}
	text := principleText(principleReport{Lines: lines, Public: true})
	if !strings.Contains(text, "- 3 principles from organization fabrikam: 2 pass, 1 fails") || !strings.Contains(text, "- ✓ Small pull requests") ||
		strings.Contains(text, "Hidden") || strings.Contains(text, "secret reason") {
		t.Fatalf("public:\n%s", text)
	}
	run := github.CheckRun{Status: "completed", Conclusion: "success"}
	run.Output.Title = "Can be merged"
	ans := mergeAnswer{Decision: mergerule.Decision{Allowed: true}}
	applyPrinciples(&run, &ans, principleReport{Lines: lines, Public: true})
	if run.Conclusion != "failure" || run.Output.Title != "1 principle fails" || strings.Contains(run.Output.Title, "Hidden") || ans.Allowed {
		t.Fatalf("public failing: %q %q allowed %v", run.Conclusion, run.Output.Title, ans.Allowed)
	}
	if text := principleText(principleReport{Lines: lines}); !strings.Contains(text, "- ✗ Hidden two: secret reason") || strings.Contains(text, "from organization") {
		t.Fatalf("private:\n%s", text)
	}
}

// A decision that lets Mergepace merge doesn't once a Block-merge
// principle fails, or the principles can't be read; a failing Warn keeps
// it.
func TestApplyPrinciplesHolds(t *testing.T) {
	t.Parallel()
	warn := principleResult{Rule: agentrules.Rule{Title: "Small", Principle: agentrules.Principle{CheckedBy: agentrules.ByRule, WhenFails: agentrules.Warn}},
		Result: principles.Result{Outcome: principles.Fail, Reason: "812 lines (most 400)"}}
	block := warn
	block.Rule.Title, block.Rule.WhenFails = "Tests with code", agentrules.SendBack
	for name, c := range map[string]struct {
		rep           principleReport
		status, title string
		allowed       bool
	}{
		"warn":      {principleReport{Lines: []principleResult{warn}}, "completed", "Can be merged", true},
		"send back": {principleReport{Lines: []principleResult{warn, block}}, "completed", "A principle fails: Tests with code", false},
		"unread":    {principleReport{Unread: true}, "in_progress", "Waiting: the rules for agents couldn't be read just now", false},
	} {
		run := github.CheckRun{Status: "completed", Conclusion: "success", DetailsURL: "https://x/r"}
		run.Output.Title, run.Output.Summary = "Can be merged", "Reason."+checkWhyLabel+"https://x/r\n\nSee or change the rules: https://x/rules"
		ans := mergeAnswer{Decision: mergerule.Decision{Allowed: true}, MergeWith: "merge abc"}
		applyPrinciples(&run, &ans, c.rep)
		if run.Status != c.status || run.Output.Title != c.title || ans.Allowed != c.allowed || (ans.MergeWith == "") == c.allowed {
			t.Errorf("%s: %s %q allowed %v merge_with %q", name, run.Status, run.Output.Title, ans.Allowed, ans.MergeWith)
		}
		if !(strings.HasPrefix(run.Output.Summary, "Reason.\n\n**Principles:**") || (c.rep.Unread && strings.HasPrefix(run.Output.Summary, "Reason.\n\n**Rules for agents:**"))) || !strings.HasSuffix(run.Output.Summary, "\n\nWhy: https://x/r\n\nSee or change the rules: https://x/rules") {
			t.Errorf("%s: summary %q", name, run.Output.Summary)
		}
	}
}

// What can't be read for one check fails that check (fail closed): line
// counts past the files read fail max_lines, unread code and test patterns
// fail code_without_tests, and a principle with no check fails.
func TestEvaluatePrincipleFailsClosed(t *testing.T) {
	t.Parallel()
	files := principles.Input{Files: []principles.File{{Path: "a.go", Additions: 1}}}
	rule := func(c *principles.Check) agentrules.Rule {
		return agentrules.Rule{Principle: agentrules.Principle{CheckedBy: agentrules.ByRule, Check: c}}
	}
	if r := evaluatePrinciple(rule(&principles.Check{Kind: principles.MaxLines, Max: 10}), principleIn{Input: files}); r.Outcome != principles.Pass {
		t.Fatalf("max_lines read: %+v", r)
	}
	if r := evaluatePrinciple(rule(&principles.Check{Kind: principles.MaxLines, Max: 10}), principleIn{Input: files, linesUnknown: true}); r.Outcome != principles.Fail {
		t.Fatalf("max_lines unknown: %+v", r)
	}
	tests := &principles.Check{Kind: principles.CodeWithoutTests, Pairs: []principles.Pair{{Code: "**/*.go", Test: "**/*_test.go"}}}
	if r := evaluatePrinciple(rule(tests), principleIn{Input: files, foundUnread: true}); r.Outcome != principles.Fail {
		t.Fatalf("code_without_tests unread: %+v", r)
	}
	if r := evaluatePrinciple(rule(nil), principleIn{Input: files}); r.Outcome != principles.Fail {
		t.Fatalf("no check: %+v", r)
	}
}

func TestUnreadRulesTitle(t *testing.T) {
	t.Parallel()
	run := github.CheckRun{Status: "completed", Conclusion: "success"}
	ans := mergeAnswer{Decision: mergerule.Decision{Allowed: true}}
	applyPrinciples(&run, &ans, principleReport{Unread: true})
	if run.Output.Title != "Waiting: the rules for agents couldn't be read just now" || strings.Contains(run.Output.Title, "principles") || ans.Allowed {
		t.Fatalf("title %q allowed %v", run.Output.Title, ans.Allowed)
	}
}
