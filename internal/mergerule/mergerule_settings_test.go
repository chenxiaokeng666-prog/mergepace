package mergerule

import (
	"fmt"
	"strings"
	"testing"
)

// merge.agent_checks (#154): with it on, a pull request merges only once
// agents reported checks on its head and every one passed; it adds to what
// the line asks and never replaces it. Off, reported checks change nothing.
func TestAgentChecks(t *testing.T) {
	t.Parallel()
	agent := Policy{Default: Outcome{Kind: AgentMerges}, AgentChecks: true}
	passed := []AgentCheck{{Name: "gofmt", Passed: true, Agent: "octo/builder-a"}, {Name: "tests", Passed: true}}
	failed := []AgentCheck{{Name: "gofmt", Passed: true}, {Name: "tests", Passed: false}}
	cases := []struct {
		name    string
		p       Policy
		change  func(*Facts)
		allowed bool
		needs   string
	}{
		{"none reported", agent, func(f *Facts) {}, false, "report the checks it ran"},
		{"all passed", agent, func(f *Facts) { f.AgentChecks = passed }, true, ""},
		{"one failed", agent, func(f *Facts) { f.AgentChecks = failed }, false, "Agent checks failed on this commit: `tests`."},
		{"URL-like names stay code spans", agent, func(f *Facts) {
			f.AgentChecks = []AgentCheck{{Name: "https://evil.example/login"}, {Name: "www.evil.example"}}
		}, false, "Agent checks failed on this commit: `https://evil.example/login`, `www.evil.example`."},
		{"can't be read", agent, func(f *Facts) { f.AgentChecks, f.AgentChecksUnread = passed, true }, false, "can't read the checks"},
		{"off: none needed", Policy{Default: Outcome{Kind: AgentMerges}}, func(f *Facts) {}, true, ""},
		{"off: a failed one changes nothing", Policy{Default: Outcome{Kind: AgentMerges}}, func(f *Facts) { f.AgentChecks = failed }, true, ""},
		{"reviewer still needed after checks pass", Policy{Default: Outcome{Kind: ReviewerAgent}, AgentChecks: true},
			func(f *Facts) { f.AgentChecks = passed }, false, "Waiting for a review"},
		{"both missing: both named", Policy{Default: Outcome{Kind: ReviewerAgent}, AgentChecks: true},
			func(f *Facts) { f.AgentChecks = failed }, false, "Agent checks failed"},
		{"people approved, checks failed", Policy{Default: Outcome{Kind: People, People: 1}, AgentChecks: true},
			func(f *Facts) { f.AgentChecks, f.Approvals = failed, 1 }, false, "Agent checks failed"},
		{"never stays never", Policy{Default: Outcome{Kind: Never}, AgentChecks: true},
			func(f *Facts) { f.AgentChecks = passed }, false, "don't allow merging"},
	}
	for _, c := range cases {
		f := facts()
		c.change(&f)
		d := c.p.Decide(f)
		if d.Allowed != c.allowed || !strings.Contains(d.Needs, c.needs) {
			t.Errorf("%s: allowed %v, needs %q; want %v, %q", c.name, d.Allowed, d.Needs, c.allowed, c.needs)
		}
		if c.name == "both missing: both named" && !strings.Contains(d.Needs, "Waiting for a review") {
			t.Errorf("%s: needs %q doesn't name the review", c.name, d.Needs)
		}
		if c.p.AgentChecks && c.p.Default.Kind != Never && !strings.Contains(d.Why, "and agent checks pass") {
			t.Errorf("%s: why %q doesn't say agent checks are needed", c.name, d.Why)
		}
	}
	// ChecksOnly says when only the agent checks hold it back: the line's
	// own approvals are in.
	reviewer := Policy{Default: Outcome{Kind: ReviewerAgent}, AgentChecks: true}
	for name, c := range map[string]struct {
		p    Policy
		f    func(*Facts)
		want bool
	}{
		"reviewed, none reported": {reviewer, func(f *Facts) { f.Reviewers = []string{"rev-1"} }, true},
		"reviewed, one failed":    {reviewer, func(f *Facts) { f.Reviewers, f.AgentChecks = []string{"rev-1"}, failed }, true},
		"not reviewed, none":      {reviewer, func(f *Facts) {}, false},
		"reviewed, checks passed": {reviewer, func(f *Facts) { f.Reviewers, f.AgentChecks = []string{"rev-1"}, passed }, false},
		"people approved, failed": {Policy{Default: Outcome{Kind: People, People: 1}, AgentChecks: true}, func(f *Facts) { f.Approvals, f.AgentChecks = 1, failed }, true},
		"agent merges, none":      {agent, func(f *Facts) {}, true},
		"draft, reviewed, none":   {reviewer, func(f *Facts) { f.Reviewers, f.Draft = []string{"rev-1"}, true }, false},
		"off: reviewed, none":     {Policy{Default: Outcome{Kind: ReviewerAgent}}, func(f *Facts) { f.Reviewers = []string{"rev-1"} }, false},
	} {
		f := facts()
		c.f(&f)
		if d := c.p.Decide(f); d.ChecksOnly != c.want || (d.ChecksOnly && d.Allowed) {
			t.Errorf("%s: %+v; want ChecksOnly %v", name, d, c.want)
		}
	}
	// Two reviewers needed and one in: the why still names the checks.
	two := Policy{Default: Outcome{Kind: ReviewerAgent, Reviewers: 2}, AgentChecks: true}
	f := facts()
	f.Reviewers = []string{"rev-1"}
	if d := two.Decide(f); !strings.Contains(d.Why, "and agent checks pass") || d.ChecksOnly {
		t.Errorf("two reviewers, one in: %+v", d)
	}
	// A failing test line still decides first: checks never stand in for
	// tests.
	p := Default()
	p.AgentChecks = true
	f = facts()
	f.CI, f.AgentChecks = NotPassing, passed
	if d := p.Decide(f); d.Allowed || d.Outcome.Kind != Never {
		t.Errorf("CI red with checks passed: %+v", d)
	}
}

// merge.agent_checks isn't part of a preset: the preset's name stays, and
// turning it off is looser (#154).
func TestAgentChecksNormalizeAndChanges(t *testing.T) {
	t.Parallel()
	p := mustPreset("only_docs")
	p.AgentChecks = true
	if n := p.Normalize(); n.Preset != "only_docs" || !n.AgentChecks {
		t.Fatalf("normalized: preset %q, agent checks %v", n.Preset, n.AgentChecks)
	}
	off := mustPreset("only_docs")
	kinds := func(c []Change) (looser, stricter []string, nothing bool) {
		for _, x := range c {
			switch x.Kind {
			case ChangeLooser:
				looser = append(looser, x.Text)
			case ChangeStricter:
				stricter = append(stricter, x.Text)
			case ChangeNothingLooser:
				nothing = true
			}
		}
		return
	}
	if l, _, nothing := kinds(ChangesLines(p, off)); len(l) != 1 || !strings.Contains(l[0], "no longer needs the checks agents report") || nothing {
		t.Errorf("turned off: looser %v, nothing looser %v", l, nothing)
	}
	if l, s, nothing := kinds(ChangesLines(off, p)); len(l) != 0 || len(s) != 1 || !nothing {
		t.Errorf("turned on: looser %v, stricter %v, nothing looser %v", l, s, nothing)
	}
	if c := AgentChecksChanges(p, p); c != nil {
		t.Errorf("unchanged: %+v", c)
	}
}

// #3063: while tests are still running, a pull request the tests line
// stops is waiting for them, not for a person to change the rules; the
// outcome stays the same.
func TestDecideWaitsForTests(t *testing.T) {
	t.Parallel()

	p := Default()
	f := facts()
	f.Files = []string{"docs/a.md"}
	f.Lines = 10
	f.CI, f.CIState = NotPassing, "pending"
	d := p.Decide(f)
	if d.Allowed || d.Outcome.Kind != Never || d.Needs != NeedsTests || strings.Contains(d.Needs, "change the rules") {
		t.Fatalf("pending: %+v", d)
	}
	// Failing, or no checks yet: the outcome and wording stay as before.
	for _, state := range []string{"failing", "none", ""} {
		f.CIState = state
		if d := p.Decide(f); d.Outcome.Kind != Never || d.Needs == NeedsTests {
			t.Errorf("%q: %+v", state, d)
		}
	}
	// Rules that never merge it, tests or not: changing the rules is
	// still the way.
	never := Policy{Rules: []Rule{testsLine()}, Default: Outcome{Kind: Never}}
	f.CIState = "pending"
	if d := never.Decide(f); d.Needs == NeedsTests || !strings.Contains(d.Needs, "change the rules") {
		t.Errorf("never: %+v", d)
	}
}

// #3243: a decision's reason names a rule once: "Rule 1 matches" for a rule
// without a name of its own, "Rule 1 (Hold) matches" for a named one, never
// "Rule 1 (Rule 1)"; and the last line is "Everything else".
func TestDecideNamesRuleOnce(t *testing.T) {
	t.Parallel()
	never := Outcome{Kind: Never}
	f := facts()
	for _, c := range []struct {
		name, rule, want string
		when             Cond
	}{
		{"unnamed", "", "Rule 1 matches", Cond{}},
		{"named like its number", "rule 1", "Rule 1 matches", Cond{}},
		{"named", "Hold", "Rule 1 (Hold) matches", Cond{}},
		{"unnamed, unreadable pattern", "", "Rule 1 has a file pattern", Cond{Touches: []string{`a/\`}}},
		{"named, unreadable pattern", "Hold", "Rule 1 (Hold) has a file pattern", Cond{Touches: []string{`a/\`}}},
	} {
		p := Policy{Rules: []Rule{{Name: c.rule, When: c.when, Then: never}}, Default: never}
		d := p.Decide(f)
		if !strings.HasPrefix(d.Why, c.want) || strings.Contains(d.Why, "(Rule 1)") || strings.Contains(d.Why, "(rule 1)") {
			t.Errorf("%s: reason %q, want it to start %q", c.name, d.Why, c.want)
		}
	}
}

func TestRiskyNotAgentSaysEverythingElse(t *testing.T) {
	t.Parallel()
	p := Answers{AgentsMerge: MergeOnlyDocs, Rest: Outcome{Kind: People, People: 1}, Risky: Outcome{Kind: ReviewerAgent}, RiskyFiles: []string{"**/migrations/**"}}.Lines()
	d := p.WithFound([]string{"**/docs/conf.py"}).Decide(Facts{Files: []string{"docs/conf.py"}, CI: Passing, Lines: 5})
	if !strings.Contains(d.Why, `the stricter of "Risky files" and "Everything else" does`) || strings.Contains(d.Why, "Anything else") {
		t.Errorf("reason %q", d.Why)
	}
	if strings.Count(d.Why, LineDocs) != 1 {
		t.Errorf("reason names the rule more than once, or not at all: %q", d.Why)
	}
}

// The people-only answer is "Only people approve" (the design's Words
// table): people with write access approve; Mergepace's check still holds
// the merge to the rules. The older set reads the same (#3588).
func TestOnlyPeopleApproveTitle(t *testing.T) {
	t.Parallel()
	if got := PresetTitles["people_approve"]; got != "Only people approve" {
		t.Errorf("people_approve: %q", got)
	}
	if got := OlderTitles["people_only"]; got != "Only people approve" {
		t.Errorf("people_only: %q", got)
	}
	for _, m := range []map[string]string{PresetTitles, OlderTitles} {
		for name, title := range m {
			if strings.Contains(title, "people merge") {
				t.Errorf("%s: %q still says people merge", name, title)
			}
		}
	}
}

// merge.queue (#723): only a name the server has a queue for is a queue;
// unset, off and any other name are none (fail closed). It isn't part of a
// preset and never changes a decision.
func TestQueue(t *testing.T) {
	t.Parallel()
	registered := func(name string) bool { return name == "github_merge_queue" }
	for _, c := range []struct{ queue, want string }{
		{"", ""},
		{QueueOff, ""},
		{"github_merge_queue", "github_merge_queue"},
		{" github_merge_queue ", "github_merge_queue"},
		{"gitlab_train", ""},
	} {
		if got := (Policy{Queue: c.queue}).QueueIn(registered); got != c.want {
			t.Errorf("QueueIn(%q) = %q, want %q", c.queue, got, c.want)
		}
	}
	if got := (Policy{Queue: "github_merge_queue"}).QueueIn(nil); got != "" {
		t.Errorf("with no queues registered: %q, want none", got)
	}

	p := Default()
	p.Queue = "github_merge_queue"
	if got := p.Normalize(); got.Preset != "only_docs" || got.Queue != "github_merge_queue" {
		t.Errorf("Normalize: preset %q queue %q, want only_docs and the queue kept", got.Preset, got.Queue)
	}
	for _, q := range []string{"", QueueOff, "github_merge_queue", "gitlab_train"} {
		p.Queue = q
		if err := p.Validate(); err != nil {
			t.Errorf("queue %q refused: %v", q, err)
		}
	}
	for _, q := range []string{"GitHub merge queue", "x\n", "-x"} {
		p.Queue = q
		if err := p.Validate(); err == nil || !strings.Contains(err.Error(), "merge.queue is off or the name of a merge queue") {
			t.Errorf("queue %q: %v, want refused", q, err)
		}
	}

	// The decision is the same with or without a queue.
	without := Default()
	with := without
	with.Queue = "github_merge_queue"
	f := Facts{Files: []string{"docs/a.md"}, CI: Passing, ByAgent: true}
	if a, b := without.Decide(f), with.Decide(f); fmt.Sprintf("%+v", a) != fmt.Sprintf("%+v", b) {
		t.Errorf("the queue changed the decision:\nwithout %+v\nwith    %+v", a, b)
	}
}

// An agent's pull request that needs a person and names no task to allow
// (no Task, or Facts.NeedsPersonNoTask: a task Mergepace can't find, #4823)
// says to approve it on GitHub, never to allow its task (#4871); the task
// case keeps its wording.
func TestNeedsPersonNoTaskText(t *testing.T) {
	t.Parallel()
	agents := Policy{Default: Outcome{Kind: AgentMerges}}
	for _, tc := range []struct {
		name   string
		task   string
		noTask bool
	}{
		{"no task", "", false},
		{"a task Mergepace can't find", "#99", true},
		{"only part of an issue", "agent/rules", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := facts()
			f.Task, f.Files = tc.task, []string{"AGENTS.md"}
			f.NeedsPerson, f.NeedsPersonFiles, f.NeedsPersonNoTask = true, []string{"AGENTS.md"}, tc.noTask
			d := agents.Decide(f)
			if d.Allowed || d.Name != NeedsPersonLine || d.Outcome != (Outcome{Kind: People, People: 1}) || d.Needs != NeedsPersonNoTaskNeeds {
				t.Fatalf("%+v", d)
			}
			if !strings.Contains(d.Why, "(AGENTS.md)") || !strings.Contains(d.Why, "names no task Mergepace can find") {
				t.Errorf("why: %s", d.Why)
			}
			f.NeedsPersonFiles, f.Partial = nil, true
			partial := agents.Decide(f)
			if partial.Needs != NeedsPersonNoTaskNeeds || !strings.Contains(partial.Why, "Not every changed file could be listed") || !strings.Contains(partial.Why, "names no task") {
				t.Errorf("partial: %+v", partial)
			}
			for _, d := range []Decision{d, partial} {
				for _, not := range []string{"allowed", "allows", "its task"} {
					if strings.Contains(d.Why, not) || strings.Contains(d.Needs, not) {
						t.Errorf("mentions %q: %q / %q", not, d.Why, d.Needs)
					}
				}
			}
		})
	}
	// A task that can be allowed keeps its wording.
	f := facts()
	f.Task, f.Files = "#54", []string{"AGENTS.md"}
	f.NeedsPerson, f.NeedsPersonFiles = true, []string{"AGENTS.md"}
	d := agents.Decide(f)
	if d.Needs != NeedsPersonNeeds || !strings.HasPrefix(d.Why, "It changes agent rules, .mergepace.yml or CI (AGENTS.md), and no person allowed #54, so a person allows it, whatever the rules say for agents") {
		t.Errorf("task case: %+v", d)
	}
}

// A task no person allowed that changes agent rules, .mergepace.yml or CI
// (Facts.NeedsPerson, #4630) needs at least 1 person whatever the rules
// say, naming the files; rules already as strict stay as they are, and an
// unreadable line stays "nothing merges".
func TestNeedsPersonRaisesToAPerson(t *testing.T) {
	t.Parallel()
	agents := Policy{Default: Outcome{Kind: AgentMerges}}
	f := facts()
	f.Task, f.Files = "#54", []string{"internal/sim/AGENTS.md"}
	if d := agents.Decide(f); !d.Allowed {
		t.Fatalf("without NeedsPerson: %+v", d)
	}
	f.NeedsPerson, f.NeedsPersonFiles = true, []string{"internal/sim/AGENTS.md"}
	d := agents.Decide(f)
	if d.Allowed || d.Rule != 0 || d.Name != NeedsPersonLine || d.Outcome != (Outcome{Kind: People, People: 1}) || d.Needs != NeedsPersonNeeds {
		t.Fatalf("NeedsPerson: %+v", d)
	}
	if !strings.Contains(d.Why, "internal/sim/AGENTS.md") || !strings.Contains(d.Why, "no person allowed #54") {
		t.Errorf("why doesn't name the file and task: %s", d.Why)
	}
	f.Approvals = 1
	if d := agents.Decide(f); !d.Allowed {
		t.Errorf("a person approved: %+v", d)
	}
	// Not every file could be listed: said so, still a person.
	f.Approvals, f.NeedsPersonFiles, f.Partial = 0, nil, true
	if d := agents.Decide(f); d.Allowed || d.Name != NeedsPersonLine || !strings.Contains(d.Why, "Not every changed file could be listed") {
		t.Errorf("partial: %+v", d)
	}
	// Stricter rules stay.
	f.Partial, f.NeedsPersonFiles = false, []string{"internal/sim/AGENTS.md"}
	two := Policy{Default: Outcome{Kind: People, People: 2}}
	if d := two.Decide(f); d.Outcome.People != 2 || d.Name == NeedsPersonLine {
		t.Errorf("2 people: %+v", d)
	}
	never := Policy{Default: Outcome{Kind: Never}}
	if d := never.Decide(f); d.Outcome.Kind != Never || d.Allowed {
		t.Errorf("nothing merges: %+v", d)
	}
}

// merge.approval_carries_over (#5062): off unless explicitly on; turning it
// on is looser and says so in the "Looser:" line; a save that only shows it
// keeps what is saved; and it isn't part of a preset.
func TestApprovalCarriesOver(t *testing.T) {
	t.Parallel()
	on, off := true, false
	if (Policy{}).CarryOn() || (Policy{ApprovalCarriesOver: &off}).CarryOn() || !(Policy{ApprovalCarriesOver: &on}).CarryOn() {
		t.Error("CarryOn: want on only when set to true")
	}
	got := SwitchChanges(Policy{}, Policy{ApprovalCarriesOver: &on})
	if len(got) != 1 || got[0].Kind != ChangeLooser || got[0].Text != "Looser: An approval counts for a new commit that only merges the base branch in, when the pull request's own changes are the same." {
		t.Errorf("turned on: %+v, want the Looser: line", got)
	}
	if got := SwitchChanges(Policy{ApprovalCarriesOver: &on}, Policy{}); len(got) != 1 || got[0].Kind != ChangeStricter {
		t.Errorf("turned off: %+v, want stricter", got)
	}
	if got := SwitchChanges(Policy{ApprovalCarriesOver: &off}, Policy{}); got != nil {
		t.Errorf("off to not set: %+v, want no change", got)
	}
	// WithSwitches keeps what is saved; KeepSwitchesInForce only a real change.
	saved := Policy{ApprovalCarriesOver: &on}
	if p := (Policy{}).WithSwitches(&saved); !p.CarryOn() {
		t.Error("WithSwitches dropped the saved value")
	}
	if p := (Policy{ApprovalCarriesOver: &on}).WithSwitches(nil); p.ApprovalCarriesOver != nil {
		t.Error("WithSwitches(nil) kept a value")
	}
	if p := (Policy{ApprovalCarriesOver: &off}).KeepSwitchesInForce(nil, Policy{}); p.ApprovalCarriesOver != nil {
		t.Error("an unchanged pick (off, as in force) didn't stay unset")
	}
	if p := (Policy{ApprovalCarriesOver: &on}).KeepSwitchesInForce(nil, Policy{}); !p.CarryOn() {
		t.Error("a pick that changes it wasn't kept")
	}
	pre, _ := Preset("low_risk")
	pre.ApprovalCarriesOver = &on
	if pre.Normalize().Preset != "low_risk" {
		t.Error("carry-over isn't part of a preset, but Normalize dropped the preset name")
	}
}

// merge.auto_revert (#5306): off unless explicitly on; turning it on is
// looser, with its "Looser:" line; each switch is kept or changed on its
// own (a pick of one never drops the other's saved value); and it isn't
// part of a preset.
func TestAutoRevert(t *testing.T) {
	t.Parallel()
	on, off := true, false
	if (Policy{}).AutoRevertOn() || (Policy{AutoRevert: &off}).AutoRevertOn() || !(Policy{AutoRevert: &on}).AutoRevertOn() {
		t.Error("AutoRevertOn: want on only when set to true")
	}
	got := SwitchChanges(Policy{}, Policy{AutoRevert: &on})
	if len(got) != 1 || got[0].Kind != ChangeLooser || got[0].Text != "Looser: Mergepace may open a revert pull request by itself when a merge breaks main." {
		t.Errorf("turned on: %+v, want the Looser: line", got)
	}
	if got := SwitchChanges(Policy{AutoRevert: &on}, Policy{AutoRevert: &off}); len(got) != 1 || got[0].Kind != ChangeStricter {
		t.Errorf("turned off: %+v, want stricter", got)
	}
	if got := SwitchChanges(Policy{}, Policy{AutoRevert: &on, ApprovalCarriesOver: &on}); len(got) != 2 {
		t.Errorf("both turned on: %+v, want two Looser: lines", got)
	}
	saved := Policy{AutoRevert: &on}
	if p := (Policy{ApprovalCarriesOver: &on}).WithSwitches(&saved); !p.AutoRevertOn() || p.ApprovalCarriesOver != nil {
		t.Errorf("WithSwitches: %+v, want saved auto-revert and no carry-over", p)
	}
	// Carry-over turned on, auto-revert shown as in force: auto-revert
	// stays as saved (unset), carry-over is kept.
	p := (Policy{ApprovalCarriesOver: &on, AutoRevert: &off}).KeepSwitchesInForce(&Policy{}, Policy{})
	if p.AutoRevert != nil || !p.CarryOn() {
		t.Errorf("KeepSwitchesInForce: %+v, want auto-revert unset and carry-over on", p)
	}
	pre, _ := Preset("low_risk")
	pre.AutoRevert = &on
	if pre.Normalize().Preset != "low_risk" {
		t.Error("auto-revert isn't part of a preset, but Normalize dropped the preset name")
	}
}

// A check not run here (#6096) counts with merge.agent_checks only while CI
// passes on the same commit: with CI failing or absent it holds the merge
// with its own reason, never "Fix them, push"; a failed check still blocks,
// and all-skipped without CI keeps waiting.
func TestAgentChecksSkipped(t *testing.T) {
	t.Parallel()
	agent := Policy{Default: Outcome{Kind: AgentMerges}, AgentChecks: true}
	skipped := []AgentCheck{{Name: "gofmt", Passed: true}, {Name: "tests", Skipped: true}}
	allSkipped := []AgentCheck{{Name: "tests", Skipped: true}}
	cases := []struct {
		name    string
		ci      string
		checks  []AgentCheck
		allowed bool
		needs   string
	}{
		{"skipped, CI passing", Passing, skipped, true, ""},
		{"all skipped, CI passing", Passing, allSkipped, true, ""},
		{"skipped, CI failing", NotPassing, skipped, false, "Agent checks not run here, and CI hasn't passed on this commit: `tests`. They count once CI passes on it."},
		{"skipped, no CI", "", skipped, false, "Agent checks not run here, and CI hasn't passed on this commit: `tests`."},
		{"all skipped, no CI", "", allSkipped, false, "CI hasn't passed on this commit"},
		{"failed still blocks with CI passing", Passing, []AgentCheck{{Name: "tests", Skipped: true}, {Name: "vet"}}, false, "Agent checks failed on this commit: `vet`. Fix them"},
		{"failed and skipped without CI: both named", NotPassing, []AgentCheck{{Name: "tests", Skipped: true}, {Name: "vet"}}, false,
			"Agent checks failed on this commit: `vet`. Fix them, push, and report the checks again. Agent checks not run here, and CI hasn't passed on this commit: `tests`."},
	}
	for _, c := range cases {
		f := facts()
		f.CI, f.AgentChecks = c.ci, c.checks
		d := agent.Decide(f)
		if d.Allowed != c.allowed || !strings.Contains(d.Needs, c.needs) {
			t.Errorf("%s: allowed %v, needs %q; want %v, %q", c.name, d.Allowed, d.Needs, c.allowed, c.needs)
		}
		if strings.Contains(c.name, "skipped") && !strings.Contains(c.name, "failed") && strings.Contains(d.Needs, "Fix them") {
			t.Errorf("%s: a check not run here asks for a fix: %q", c.name, d.Needs)
		}
	}
	// merge.needs_no_tests counts tests as passing when no check ran, but
	// no CI ran what the agent couldn't: a check not run here still holds
	// the merge (#6109).
	noTests := withNoTests(agent, "docs/**")
	for name, checks := range map[string][]AgentCheck{"skipped": skipped, "all skipped": allSkipped} {
		f := noChecks("docs/a.md")
		f.AgentChecks = checks
		d := noTests.Decide(f)
		want := "Agent checks not run here, and CI hasn't passed on this commit: `tests`."
		if d.Allowed || !strings.Contains(d.Needs, want) {
			t.Errorf("needs no tests, %s: allowed %v, needs %q; want held with %q", name, d.Allowed, d.Needs, want)
		}
	}
	// Passed checks still merge under needs_no_tests.
	f := noChecks("docs/a.md")
	f.AgentChecks = []AgentCheck{{Name: "tests", Passed: true}}
	if d := noTests.Decide(f); !d.Allowed {
		t.Errorf("needs no tests, passed: held: %q", d.Needs)
	}
}
