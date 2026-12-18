package mergerule

import (
	"slices"
	"strings"
	"testing"
)

func TestStricterEveryPair(t *testing.T) {
	// From strictest to loosest.
	order := []Outcome{
		{Kind: "from_the_future"},
		{Kind: Never},
		{Kind: People, People: 3},
		{Kind: People, People: 2},
		{Kind: People, People: 1},
		{Kind: ReviewerAgent, Reviewers: 2},
		{Kind: ReviewerAgent},
		{Kind: AgentMerges},
	}
	for i, a := range order {
		for j, b := range order {
			got := Stricter(a, b)
			want := a
			if j < i {
				want = b
			}
			if got != want {
				t.Errorf("Stricter(%v, %v) = %v, want %v", a, b, got, want)
			}
		}
	}
}

func TestStricterUnknownKindIsStrictest(t *testing.T) {
	unknown := Outcome{Kind: "x"}
	for _, o := range []Outcome{{Kind: Never}, {Kind: People, People: 10}, {Kind: AgentMerges}} {
		if Stricter(o, unknown) != unknown || Stricter(unknown, o) != unknown {
			t.Errorf("unknown kind should beat %v", o)
		}
	}
}

// #1931: People below 1 (only Validate refuses it) ranks as 1 person, so
// Stricter never lets it read as fewer.
func TestRankPeopleBelowOneIsOnePerson(t *testing.T) {
	t.Parallel()
	one := Outcome{Kind: People, People: 1}
	for _, n := range []int{0, -1} {
		p := Outcome{Kind: People, People: n}
		if rank(p) != rank(one) {
			t.Errorf("People %d: rank %d, want %d (1 person)", n, rank(p), rank(one))
		}
		// Equally strict: Stricter keeps its first argument.
		if Stricter(p, one) != p || Stricter(one, p) != one {
			t.Errorf("People %d and 1 person should be equally strict", n)
		}
		for _, looser := range []Outcome{{Kind: AgentMerges}, {Kind: ReviewerAgent}, {Kind: ReviewerAgent, Reviewers: 2}} {
			if Stricter(looser, p) != p || Stricter(p, looser) != p {
				t.Errorf("People %d should be stricter than %v", n, looser)
			}
		}
		if Stricter(p, Outcome{Kind: People, People: 2}).People != 2 {
			t.Errorf("People %d should be looser than 2 people", n)
		}
		if got := outcomeLabel(p); got != "1 person" {
			t.Errorf("People %d: label %q, want 1 person", n, got)
		}
	}
}

func TestOutcomeLabelUnknownKind(t *testing.T) {
	if got := outcomeLabel(Outcome{Kind: "from_the_future"}); got != unknownLabel {
		t.Errorf("unknown kind: got %q, want %q", got, unknownLabel)
	}
	if got := outcomeLabel(Outcome{Kind: Never}); got != "Nobody merges it" {
		t.Errorf("never: got %q", got)
	}
	if outcomeLabel(Outcome{Kind: "x"}) == outcomeLabel(Outcome{Kind: Never}) {
		t.Error("an unknown kind needs its own label, not \"Nobody merges it\"")
	}
}

func chainFacts(ci string) Facts {
	return Facts{Number: 1, Head: "abc", Files: []string{"a.go"}, Lines: 10, CI: ci, Approvals: 0}
}

func TestDecideChainEverySetMustAllow(t *testing.T) {
	agent := Policy{Default: Outcome{Kind: AgentMerges}}
	people := Policy{Default: Outcome{Kind: People, People: 2}}
	never := Policy{Default: Outcome{Kind: Never}}
	f := chainFacts(Passing)
	f2 := f
	f2.Approvals = 2
	tests := []struct {
		name      string
		chain     []Set
		allowed   bool
		set       int
		wantSays  string
		wantLevel string
	}{
		{"all allow", []Set{{"server", agent, f}, {"project", agent, f}}, true, 0, "Everything else, from server", "server"},
		{"lower one blocks", []Set{{"server", agent, f}, {"project", people, f}}, false, 1, "Everything else, from project", "project"},
		{"higher one blocks", []Set{{"server", people, f}, {"project", agent, f}}, false, 0, "Everything else, from server", "server"},
		{"strictest blocker wins", []Set{{"server", people, f}, {"project", never, f}}, false, 1, "Everything else, from project", "project"},
		{"ties go to the highest level", []Set{{"server", never, f}, {"project", never, f}}, false, 0, "Everything else, from server", "server"},
		{"people satisfied", []Set{{"server", people, f2}, {"project", agent, f2}}, true, 0, "Everything else, from server", "server"},
		{"strictest allowing set shown when all allow", []Set{{"server", agent, f2}, {"project", people, f2}}, true, 1, "Everything else, from project", "project"},
	}
	for _, tc := range tests {
		d := DecideChain(tc.chain)
		if d.Allowed != tc.allowed || d.Set != tc.set || d.Says != tc.wantSays || d.Level != tc.wantLevel {
			t.Errorf("%s: got allowed=%v set=%d says=%q level=%q", tc.name, d.Allowed, d.Set, d.Says, d.Level)
		}
		if !d.Allowed && d.Needs == "" {
			t.Errorf("%s: a refusal says what is missing", tc.name)
		}
	}
}

func TestDecideChainLowerSetNeverDecidesLooser(t *testing.T) {
	floor := Policy{Rules: []Rule{testsLine()}, Default: Outcome{Kind: People, People: 1}}
	lower := []Policy{
		{Default: Outcome{Kind: AgentMerges}},
		{Default: Outcome{Kind: ReviewerAgent}},
		{Default: Outcome{Kind: People, People: 1}},
		{Default: Outcome{Kind: People, People: 2}},
		{Default: Outcome{Kind: Never}},
		{Default: Outcome{Kind: "x"}},
	}
	for _, ci := range []string{Passing, NotPassing, ""} {
		for _, appr := range []int{0, 1, 2} {
			f := chainFacts(ci)
			f.Approvals = appr
			alone := floor.Decide(f)
			// The lower set sees more than the floor: more approvals and
			// a trusted reviewer, so it alone would allow more.
			lf := f
			lf.Approvals = appr + 2
			lf.Reviewers = []string{"rev"}
			for _, lp := range lower {
				d := DecideChain([]Set{{"floor", floor, f}, {"lower", lp, lf}})
				if d.Allowed && !alone.Allowed {
					t.Errorf("ci=%q approvals=%d lower=%v: chain allows what the floor refuses", ci, appr, lp.Default)
				}
				if !alone.Allowed && rank(d.Outcome) < rank(alone.Outcome) {
					t.Errorf("ci=%q approvals=%d lower=%v: shown outcome %v is looser than the floor's %v", ci, appr, lp.Default, d.Outcome, alone.Outcome)
				}
			}
		}
	}
}

func TestDecideChainSaysLine(t *testing.T) {
	floor := Policy{Rules: []Rule{testsLine()}, Default: Outcome{Kind: AgentMerges}}
	proj := Policy{Default: Outcome{Kind: People, People: 1}}
	d := DecideChain([]Set{{"this server's minimum", floor, chainFacts(NotPassing)}, {"project Mobile app", proj, chainFacts(NotPassing)}})
	if d.Allowed || d.Says != "Rule 1 (Tests not passing), from this server's minimum" {
		t.Errorf("got %v %q", d.Allowed, d.Says)
	}
	d = DecideChain([]Set{{"this server's minimum", floor, chainFacts(Passing)}, {"project Mobile app", proj, chainFacts(Passing)}})
	if d.Allowed || d.Says != "Everything else, from project Mobile app" {
		t.Errorf("got %v %q", d.Allowed, d.Says)
	}
	unnamed := Policy{Rules: []Rule{{When: Cond{}, Then: Outcome{Kind: Never}}}}
	if d := DecideChain([]Set{{"", unnamed, chainFacts(Passing)}}); d.Says != "Rule 1" {
		t.Errorf("unnamed line without level: %q", d.Says)
	}
}

func TestDecideChainEmptyAllowsNothing(t *testing.T) {
	d := DecideChain(nil)
	if d.Allowed || d.Set != -1 || d.Needs == "" {
		t.Errorf("got %+v", d)
	}
}

func TestDecideChainWaitsForCI(t *testing.T) {
	floor := Policy{Rules: []Rule{testsLine()}, Default: Outcome{Kind: AgentMerges}}
	proj := Policy{Default: Outcome{Kind: AgentMerges}}
	d := DecideChain([]Set{{"server", floor, chainFacts(NotPassing)}, {"project", proj, chainFacts(NotPassing)}})
	if d.Allowed || !d.WaitsForCI {
		t.Errorf("should wait for tests: %+v", d)
	}
	// Tests are green for one set only: still counted as passing for all.
	d = DecideChain([]Set{{"server", floor, chainFacts(NotPassing)}, {"project", proj, chainFacts(Passing)}})
	if !d.WaitsForCI {
		t.Errorf("should wait for tests when only one set sees them failing")
	}
	// Passing already: nothing to wait for.
	d = DecideChain([]Set{{"server", floor, chainFacts(Passing)}, {"project", proj, chainFacts(Passing)}})
	if d.WaitsForCI || !d.Allowed {
		t.Errorf("got %+v", d)
	}
	// Per-set facts: same outcome kind, but green tests turn a refusal into
	// an allow (the project has a reviewer, the server has none).
	srv := Policy{Rules: []Rule{testsLine()}, Default: Outcome{Kind: AgentMerges}}
	srv.Rules[0].Then = Outcome{Kind: ReviewerAgent}
	prj := Policy{Default: Outcome{Kind: ReviewerAgent}}
	pf := chainFacts(NotPassing)
	pf.Reviewers = []string{"rev"}
	d = DecideChain([]Set{{"server", srv, chainFacts(NotPassing)}, {"project", prj, pf}})
	if d.Allowed || !d.WaitsForCI {
		t.Errorf("should wait for tests with per-set facts: %+v", d)
	}
	// Tests failing, but the rules would still say the same once green.
	never := Policy{Default: Outcome{Kind: Never}}
	d = DecideChain([]Set{{"server", never, chainFacts(NotPassing)}})
	if d.WaitsForCI {
		t.Errorf("green tests wouldn't change a flat refusal")
	}
}

func TestLooserAnswer1EveryPair(t *testing.T) {
	all := []string{MergeNothing, MergeOnlyDocs, MergeSmall, MergeEverything}
	// looser[old][new]
	rankOf := map[string]int{MergeNothing: 0, MergeOnlyDocs: 1, MergeSmall: 1, MergeEverything: 2}
	for _, o := range all {
		for _, n := range all {
			want := rankOf[n] > rankOf[o] || (o != n && rankOf[n] == rankOf[o])
			got := looser1(o, n)
			if got != want {
				t.Errorf("looser1(%s, %s) = %v, want %v", o, n, got, want)
			}
		}
	}
	if !looser1(MergeOnlyDocs, MergeSmall) || !looser1(MergeSmall, MergeOnlyDocs) {
		t.Error("Only docs and Small changes are each looser than the other")
	}
	if looser1("junk", MergeNothing) || !looser1("junk", MergeSmall) || looser1(MergeEverything, "junk") {
		t.Error("an unknown answer counts as Nothing")
	}
}

func answers(m string, rest, risky Outcome) Answers {
	return Answers{AgentsMerge: m, Rest: rest, Risky: risky, RiskyFiles: Sensitive}
}

func TestLooserLines(t *testing.T) {
	people1 := Outcome{Kind: People, People: 1}
	people2 := Outcome{Kind: People, People: 2}
	rev := Outcome{Kind: ReviewerAgent}
	old := answers(MergeOnlyDocs, people2, people2)

	got := Looser(old, answers(MergeEverything, people2, people2), "organization fabrikam")
	want := []string{`Looser: question 1 was "Only docs" (organization fabrikam), now "Everything".`}
	if !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}

	got = Looser(old, answers(MergeOnlyDocs, rev, people1), "organization fabrikam")
	want = []string{
		`Looser: question 2 was "2 people" (organization fabrikam), now "A reviewer agent".`,
		`Looser: question 3 was "2 people" (organization fabrikam), now "1 person".`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}

	if got := Looser(old, old, "x"); len(got) != 0 {
		t.Errorf("same answers: %q", got)
	}
	// Stricter answers say nothing.
	if got := Looser(old, answers(MergeNothing, Outcome{Kind: People, People: 3}, Outcome{Kind: People, People: 5}), "x"); len(got) != 0 {
		t.Errorf("stricter answers: %q", got)
	}
	// Question 2 isn't asked after "Everything".
	if got := Looser(answers(MergeEverything, people2, people2), answers(MergeEverything, rev, people2), "x"); len(got) != 0 {
		t.Errorf("question 2 after Everything: %q", got)
	}
	// No source: no parenthesis.
	got = Looser(answers(MergeNothing, people1, people1), answers(MergeSmall, people1, people1), "")
	if len(got) != 1 || strings.Contains(got[0], "(") || !strings.HasPrefix(got[0], "Looser: question 1 was") {
		t.Errorf("got %q", got)
	}
	// An unknown outcome kind in the old answer counts as the strictest.
	got = Looser(answers(MergeNothing, Outcome{Kind: "x"}, people1), answers(MergeNothing, people1, people1), "x")
	if len(got) != 1 || !strings.Contains(got[0], "question 2") {
		t.Errorf("got %q", got)
	}
	// An unknown old kind going to any known one is looser, and the line
	// names it as unknown, not as "Nobody merges it".
	unknown := Outcome{Kind: "from_the_future"}
	for _, now := range []Outcome{{Kind: Never}, people2, rev, {Kind: AgentMerges}} {
		got = Looser(answers(MergeNothing, people2, unknown), answers(MergeNothing, people2, now), "organization fabrikam")
		want = []string{`Looser: question 3 was "` + unknownLabel + `" (organization fabrikam), now "` + outcomeLabel(now) + `".`}
		if !slices.Equal(got, want) {
			t.Errorf("unknown to %v: got %q, want %q", now, got, want)
		}
	}
	// Unknown to unknown: nothing is looser.
	if got := Looser(answers(MergeNothing, unknown, unknown), answers(MergeNothing, Outcome{Kind: "y"}, unknown), "x"); len(got) != 0 {
		t.Errorf("unknown to unknown: %q", got)
	}
}

// #3063: across sets too, while tests are pending the refusal waits for
// them and never says to change the rules; the decision is unchanged.
func TestDecideChainNeedsWhileTestsRun(t *testing.T) {
	t.Parallel()

	floor := Policy{Rules: []Rule{testsLine()}, Default: Outcome{Kind: AgentMerges}}
	proj := Policy{Default: Outcome{Kind: AgentMerges}}
	pending := chainFacts(NotPassing)
	pending.CIState = "pending"
	d := DecideChain([]Set{{"server", floor, pending}, {"project", proj, pending}})
	if d.Allowed || !d.WaitsForCI || d.Outcome.Kind != Never || d.Needs != NeedsTests || strings.Contains(d.Needs, "change the rules") {
		t.Fatalf("pending: %+v", d)
	}
	failing := chainFacts(NotPassing)
	failing.CIState = "failing"
	d = DecideChain([]Set{{"server", floor, failing}, {"project", proj, failing}})
	if d.Allowed || d.Needs == NeedsTests {
		t.Errorf("failing: %+v", d)
	}
}
