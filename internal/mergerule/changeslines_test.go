package mergerule

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

// onlyDocs is the default rules' lines with the test helpers' risky list.
func onlyDocs() Policy {
	return Answers{AgentsMerge: MergeOnlyDocs, Rest: agent, Risky: person1, RiskyFiles: risky}.Lines()
}

func clonePolicy(p Policy) Policy {
	p.Rules = slices.Clone(p.Rules)
	return p
}

func TestChangesLinesSameLines(t *testing.T) {
	p := onlyDocs()
	got := ChangesLines(p, clonePolicy(p))
	sameTexts(t, "same", got, []string{"Nothing gets looser."})
	// Names and the case of patterns and labels don't count.
	q := clonePolicy(p)
	q.Rules[3].Name = "Something else"
	q.Rules[1].When.Touches = []string{"**/AUTH/**", ".github/**"}
	if k := kinds(ChangesLines(p, q)); !slices.Equal(k, []string{ChangeNothingLooser}) {
		t.Errorf("renamed: got %q", texts(ChangesLines(p, q)))
	}
}

func TestChangesLinesOutcome(t *testing.T) {
	p := onlyDocs()
	q := clonePolicy(p)
	q.Rules[1].Then = agent // risky files: 1 person → a reviewer agent
	q.Default = person1     // anything else: a reviewer agent → 1 person
	sameTexts(t, "outcome", ChangesLines(p, q), []string{
		`Looser: "Risky files" was 1 person, now a reviewer agent.`,
		`Stricter: "Everything else" was a reviewer agent, now 1 person.`,
	})
}

// The security-alert line is drawn and checked like any other (alerts_line).
func TestChangesLinesAlertsLine(t *testing.T) {
	p := onlyDocs()
	q := clonePolicy(p)
	q.Rules[2].Then = merges
	sameTexts(t, "alerts", ChangesLines(p, q), []string{
		`Looser: "Security alert open" was 1 person, now the agent merges it.`,
	})
	q.Rules[2].Then = Outcome{Kind: People, People: 2}
	sameTexts(t, "alerts stricter", ChangesLines(p, q), []string{
		"Nothing gets looser.",
		`Stricter: "Security alert open" was 1 person, now 2 people.`,
	})
}

func TestChangesLinesAnythingElse(t *testing.T) {
	p := onlyDocs()
	q := clonePolicy(p)
	q.Default = merges
	sameTexts(t, "default", ChangesLines(p, q), []string{
		`Looser: "Everything else" was a reviewer agent, now the agent merges it.`,
	})
}

func TestChangesLinesRemoved(t *testing.T) {
	p := onlyDocs()
	// Removing "Docs" (the agent merges it) is stricter for those pull
	// requests: just removed.
	q := clonePolicy(p)
	q.Rules = slices.Delete(q.Rules, 4, 5)
	sameTexts(t, "docs removed", ChangesLines(p, q), []string{
		"Nothing gets looser.",
		`Removed: line 5 "Docs" (only changes docs/** or **/*.md, at most 300 lines: the agent merges it).`,
	})
	// Removing "Risky files" lets those pull requests reach the docs line.
	q = clonePolicy(p)
	q.Rules = slices.Delete(q.Rules, 1, 2)
	got := ChangesLines(p, q)
	// Named once, with the loosest outcome its pull requests can now get.
	want := []string{
		`Looser: line 2 "Risky files" (changes **/auth/** or .github/**: 1 person approves) goes; those pull requests can now get: the agent merges it.`,
	}
	sameTexts(t, "risky removed", got, want)
}

func TestChangesLinesAdded(t *testing.T) {
	p := onlyDocs()
	q := clonePolicy(p)
	// A new line before "Everything else" that only makes it stricter.
	q.Rules = append(q.Rules, Rule{Name: "Hold", When: Cond{Labels: []string{"hold"}}, Then: never})
	sameTexts(t, "added stricter", ChangesLines(p, q), []string{
		"Nothing gets looser.",
		`Added: "Hold" (has the label hold: nobody merges it).`,
	})
	// A new line that lets the agent merge what a reviewer agent checked.
	q = clonePolicy(p)
	q.Rules = append(q.Rules, Rule{Name: "Small", When: Cond{MaxLines: 50}, Then: merges})
	sameTexts(t, "added looser", ChangesLines(p, q), []string{
		`Looser: new line "Small" (at most 50 lines: the agent merges it); those pull requests got a reviewer agent before.`,
		`Added: "Small" (at most 50 lines: the agent merges it).`,
	})
	// Put first, it is also reached by risky pull requests and failing
	// tests: the strictest (nobody merges it) is named.
	q = clonePolicy(p)
	q.Rules = slices.Insert(q.Rules, 0, Rule{Name: "Small", When: Cond{MaxLines: 50}, Then: merges})
	got := ChangesLines(p, q)
	if g := texts(got); len(g) == 0 || g[0] != `Looser: new line "Small" (at most 50 lines: the agent merges it); those pull requests got nobody merges it before.` {
		t.Errorf("added first: got %q", g)
	}
}

func TestChangesLinesConditionChanged(t *testing.T) {
	p := onlyDocs()
	// "Docs" now allows 3,000 lines: those got a reviewer agent before.
	q := clonePolicy(p)
	q.Rules[4].When.MaxLines = 3000
	// Looser and changed at once: listed once, under "Looser:" (#3041).
	sameTexts(t, "wider", ChangesLines(p, q), []string{
		`Looser: "Docs" now checks only changes docs/** or **/*.md, at most 3000 lines (was only changes docs/** or **/*.md, at most 300 lines); some of those pull requests got a reviewer agent before, now the agent merges it.`,
	})
	// Removing the size limit: the same, one "Looser:" line and no
	// "Changed:" line.
	q.Rules[4].When.MaxLines = 0
	sameTexts(t, "no size limit", ChangesLines(p, q), []string{
		`Looser: "Docs" now checks only changes docs/** or **/*.md (was only changes docs/** or **/*.md, at most 300 lines); some of those pull requests got a reviewer agent before, now the agent merges it.`,
	})
	// Narrower: nothing looser.
	q.Rules[4].When.MaxLines = 30
	sameTexts(t, "narrower", ChangesLines(p, q), []string{
		"Nothing gets looser.",
		`Changed: "Docs" now checks only changes docs/** or **/*.md, at most 30 lines (was only changes docs/** or **/*.md, at most 300 lines).`,
	})
	// The risky-files line lists fewer patterns: those pull requests can
	// reach the docs line now.
	q = clonePolicy(p)
	q.Rules[1].When.Touches = []string{"**/auth/**"}
	got := ChangesLines(p, q)
	if !slices.Contains(kinds(got), ChangeLooser) || !slices.Contains(texts(got), "Which files? Removed: .github/**.") {
		t.Errorf("fewer risky patterns: got %q", texts(got))
	}
}

// A change that is both looser and changed is listed once, under
// "Looser:", and no looser change is dropped for it (#3041): a line that
// only loosens keeps its "Looser:" line, and a line whose new conditions
// another line's "Looser:" sentence names gets no "Changed:" line.
func TestChangesLinesLooserWinsOverChanged(t *testing.T) {
	p := onlyDocs()
	q := clonePolicy(p)
	q.Rules[2].When = Cond{Labels: []string{"x"}} // a security alert → the label x
	q.Rules[4].Then = agent                       // "Docs": stricter only
	q.Default = merges                            // only looser
	sameTexts(t, "looser and changed", ChangesLines(p, q), []string{
		`Looser: "Security alert open" now checks has the label x (was has a security alert open); pull requests it no longer matches can now get: a reviewer agent approves first.`,
		`Looser: "Security alert open" now checks has the label x (was has a security alert open); pull requests it no longer matches can now get: the agent merges it.`,
		`Looser: "Everything else" was a reviewer agent, now the agent merges it.`,
		`Stricter: "Docs" was the agent merges it, now a reviewer agent.`,
	})
	// A new condition that isn't looser is still listed as changed.
	q = clonePolicy(p)
	q.Rules[1].When.Touches = append(slices.Clone(q.Rules[1].When.Touches), "migrations/**")
	got := ChangesLines(p, q)
	if !slices.Contains(kinds(got), ChangeChanged) || slices.Contains(kinds(got), ChangeLooser) {
		t.Errorf("stricter condition: got %q", texts(got))
	}
}

// A pattern no line lists any more stops counting as risky (unless the
// built-in list has it), even where no outcome changes.
func TestChangesLinesRiskyPaths(t *testing.T) {
	p := onlyDocs()
	p.Default = person1
	p.Rules = append(p.Rules, Rule{Name: "Billing", When: Cond{Touches: []string{"src/billing.go"}}, Then: person1})
	q := clonePolicy(p)
	q.Rules = q.Rules[:len(q.Rules)-1]
	sameTexts(t, "billing", ChangesLines(p, q), []string{
		"Looser: no line lists src/billing.go any more, so those files no longer count as risky.",
		`Removed: line 6 "Billing" (changes src/billing.go: 1 person approves).`,
	})
	// The built-in list stays risky without a line.
	q = clonePolicy(p)
	q.Rules[1].When.Touches = []string{"**/auth/**"}
	if got := texts(ChangesLines(p, q)); slices.Contains(got, "Looser: no line lists .github/** any more, so those files no longer count as risky.") {
		t.Errorf("built-in pattern: got %q", got)
	}
}

// A moved line is looser when a pull request it now decides first had a
// stricter outcome before.
func TestChangesLinesMoved(t *testing.T) {
	p := onlyDocs()
	q := clonePolicy(p)
	// "Docs" above "Risky files": docs changes under .github/ now merge.
	q.Rules[1], q.Rules[4] = q.Rules[4], q.Rules[1]
	got := ChangesLines(p, q)
	if g := texts(got); len(g) == 0 || g[0] != `Looser: "Docs" now comes before "Risky files"; pull requests both match got 1 person, now the agent merges it.` {
		t.Errorf("docs up: got %q", g)
	}
	if !slices.Contains(kinds(got), ChangeMoved) {
		t.Errorf("docs up: no Moved line in %q", texts(got))
	}
	// Two lines that no pull request meets both of change places: nothing
	// gets looser.
	r := Policy{Rules: []Rule{testsRule, {Name: "Agents", When: Cond{OpenedBy: ByAgent}, Then: agent}, {Name: "People", When: Cond{OpenedBy: ByPerson}, Then: merges}}, Default: person1}
	s := clonePolicy(r)
	s.Rules[1], s.Rules[2] = s.Rules[2], s.Rules[1]
	sameTexts(t, "disjoint", ChangesLines(r, s), []string{
		"Nothing gets looser.",
		`Moved: "Agents" is now line 3 (was line 2).`,
	})
}

// moved_tests_line: the saved tests line isn't first; Customize moves it to
// the top as a pending change.
func TestChangesLinesTestsLineMoved(t *testing.T) {
	saved := thisRepository() // risky, alerts, tests, docs, small
	if TestsLineFirst(saved) {
		t.Fatal("this repository's tests line is third")
	}
	now := MoveTestsFirst(saved)
	if !TestsLineFirst(now) || !TestsLineFirst(MoveTestsFirst(Policy{Default: agent})) {
		t.Fatal("MoveTestsFirst didn't put the tests line first")
	}
	if !isTestsLine(saved.Rules[2]) || saved.Rules[0].Name != "Risky files" {
		t.Fatal("MoveTestsFirst changed the saved lines")
	}
	sameTexts(t, "tests moved", ChangesLines(saved, now), []string{
		"Nothing gets looser.",
		`Moved: "Tests not passing" goes to the top, so failing tests block every pull request.`,
	})
}

func TestChangesLinesInvalidSaysNothing(t *testing.T) {
	q := onlyDocs()
	q.Rules[1].Then = Outcome{Kind: People}
	if got := ChangesLines(onlyDocs(), q); got != nil {
		t.Errorf("got %q, want nothing", texts(got))
	}
}

func TestInOrder(t *testing.T) {
	for _, c := range []struct {
		order   []int
		dragged []bool
		stay    []bool
	}{
		{nil, nil, []bool{}},
		{[]int{0, 1, 2}, nil, []bool{true, true, true}},
		{[]int{2, 0, 1}, nil, []bool{false, true, true}},
		{[]int{0, 2, 1, 3}, nil, []bool{true, true, false, true}},
		// Two lines swapped: the dragged one is the one that moved.
		{[]int{1, 0}, nil, []bool{true, false}},
		{[]int{1, 0}, []bool{false, true}, []bool{true, false}},
		{[]int{1, 0}, []bool{true, false}, []bool{false, true}},
		{[]int{0, 2, 1, 3}, []bool{false, true, false, false}, []bool{true, false, true, true}},
	} {
		if got := inOrder(c.order, c.dragged); !slices.Equal(got, c.stay) {
			t.Errorf("inOrder(%v, %v) = %v, want %v", c.order, c.dragged, got, c.stay)
		}
	}
}

// Every pull request Decide treats more loosely under the new lines than
// under the saved ones, and every file that stops counting as risky, is
// reported: ChangesLines then says "Looser: …", never "Nothing gets
// looser.". Random saved lines against lines changed from them a little
// (moved, removed, added, other conditions or outcomes) or other random
// lines, each checked on random pull requests. It stays well inside CI's
// time budget (#1942) mostly through riskyOnce (each file's risk worked out
// once, not once per pull request), and also by splitting the pairs over
// parallel subtests, each with its own fixed seed.
func TestChangesLinesReportsEveryLoosening(t *testing.T) {
	t.Parallel()
	// Pull requests run without -race and try every pair; main's -race run
	// tries a tenth: the code is single-threaded, so -race finds nothing more
	// here (the full count under -race took about 13 seconds on 4 cores,
	// 13 Nov 2026, against under 2 without it).
	pairs := 3_000
	if raceOn {
		pairs = 300
	}
	const shards = 10
	var reported atomic.Int64
	// The group returns once every parallel shard is done.
	t.Run("shards", func(t *testing.T) {
		for i := range shards {
			t.Run(fmt.Sprintf("seed-%d", i), func(t *testing.T) {
				t.Parallel()
				reported.Add(int64(checkLoosening(t, rand.New(rand.NewPCG(283, uint64(400+i))), pairs/shards)))
			})
		}
	})
	// The pairs aren't all trivially "Looser". Not checked once a shard
	// failed: its partial count would add a misleading second error.
	if t.Failed() {
		return
	}
	if got := int(reported.Load()); got < pairs/10 || got > pairs*9/10 {
		t.Errorf("%d of %d pairs reported looser: the random lines need a better mix", got, pairs)
	}
}

// riskyOnce is p.Risky, working out each file's answer once: a pull
// request is risky when not every file could be listed or one of its files
// is (Risky asked about that file alone).
func riskyOnce(p Policy) func(Facts) bool {
	seen := map[string]bool{}
	return func(f Facts) bool {
		if f.Partial || len(f.Files) == 0 || len(f.Submodules) > 0 {
			return p.Risky(f)
		}
		for _, file := range f.Files {
			is, ok := seen[file]
			if !ok {
				is = p.Risky(Facts{Files: []string{file}})
				seen[file] = is
			}
			if is {
				return true
			}
		}
		return false
	}
}

// checkLoosening tries pairs random pairs of saved and new lines from rng
// (see TestChangesLinesReportsEveryLoosening) and says how many
// ChangesLines reported looser.
func checkLoosening(t *testing.T, rng *rand.Rand, pairs int) int {
	t.Helper()
	pick := func(s []string) string { return s[rng.IntN(len(s))] }
	some := func(s []string, most int) []string {
		var out []string
		for range 1 + rng.IntN(most) {
			out = append(out, pick(s))
		}
		return out
	}
	patterns := []string{"docs/**", "**/*.md", "**/auth/**", ".github/**", "**/*.sql", "src/**", "DOCS/**", "**/*_test.go", "**/README.MD"}
	files := []string{"docs/a.md", "Docs/B.MD", "README.md", "src/x.go", "src/x_test.go", "src/auth/login.go", ".github/ci.yml", "db/1.sql", "main.go"}
	labels := []string{"hold", "HOLD", "ok", "risk"}
	outcome := func() Outcome {
		switch rng.IntN(6) {
		case 0:
			return Outcome{Kind: AgentMerges}
		case 1:
			return Outcome{Kind: Never}
		case 2:
			return Outcome{Kind: ReviewerAgent, Reviewers: rng.IntN(3)}
		case 3:
			return Outcome{Kind: ReviewerAgent}
		}
		return Outcome{Kind: People, People: 1 + rng.IntN(3)}
	}
	cond := func() Cond {
		var c Cond
		for c.Describe() == "Any pull request" || rng.IntN(3) == 0 {
			switch rng.IntN(8) {
			case 0:
				c.Touches = some(patterns, 3)
			case 1:
				c.OnlyIn = some(patterns, 3)
			case 2:
				c.MaxLines = []int{1, 50, 300}[rng.IntN(3)]
			case 3:
				c.MaxFiles = []int{1, 2, 15}[rng.IntN(3)]
			case 4:
				c.Labels = some(labels, 2)
			case 5:
				c.CI = pick([]string{Passing, NotPassing})
			case 6:
				c.Alerts = pick([]string{NoAlerts, HasAlerts})
			case 7:
				c.OpenedBy = pick([]string{ByAgent, ByPerson})
			}
		}
		return c
	}
	lines := func() Policy {
		var p Policy
		switch rng.IntN(3) {
		case 0:
			p = onlyDocs()
		case 1:
			p, _ = Preset(pick(PresetNames))
		}
		p.Preset = ""
		if rng.IntN(3) == 0 {
			p.Default = outcome()
		}
		for range rng.IntN(4) {
			p.Rules = slices.Insert(p.Rules, rng.IntN(len(p.Rules)+1), Rule{Name: pick([]string{"", "x", "y"}), When: cond(), Then: outcome()})
		}
		if p.Default.Kind == "" {
			p.Default = outcome()
		}
		return p
	}
	// A few edits, as a person makes them on Customize.
	edit := func(p Policy) Policy {
		p = clonePolicy(p)
		for range 1 + rng.IntN(3) {
			n := len(p.Rules)
			switch rng.IntN(8) {
			case 0:
				if n > 1 {
					i, j := rng.IntN(n), rng.IntN(n)
					p.Rules[i], p.Rules[j] = p.Rules[j], p.Rules[i]
				}
			case 1:
				if n > 0 {
					i := rng.IntN(n)
					p.Rules = slices.Delete(p.Rules, i, i+1)
				}
			case 2:
				if n < MaxRules {
					p.Rules = slices.Insert(p.Rules, rng.IntN(n+1), Rule{Name: "new", When: cond(), Then: outcome()})
				}
			case 3:
				if n > 0 {
					p.Rules[rng.IntN(n)].Then = outcome()
				}
			case 4:
				if n > 0 {
					p.Rules[rng.IntN(n)].When = cond()
				}
			case 5:
				if n > 0 {
					// One condition dropped or widened.
					i := rng.IntN(n)
					c := p.Rules[i].When
					c.Touches = slices.Clone(c.Touches)
					switch rng.IntN(4) {
					case 0:
						c.MaxLines *= 10
					case 1:
						c.Labels = nil
					case 2:
						if len(c.Touches) > 1 {
							c.Touches = c.Touches[1:]
						} else {
							c.OnlyIn = append(slices.Clone(c.OnlyIn), pick(patterns))
						}
					case 3:
						c.CI, c.Alerts = "", ""
					}
					p.Rules[i].When = c
				}
			case 6:
				p.Default = outcome()
			case 7:
				p = MoveTestsFirst(p)
			}
		}
		return p
	}
	facts := func() Facts {
		f := Facts{
			Files:   some(files, 3),
			Partial: rng.IntN(10) == 0,
			Lines:   []int{0, 1, 2, 40, 299, 300, 301, 5000}[rng.IntN(8)],
			CI:      pick([]string{Passing, NotPassing, ""}),
			Alerts:  []int{0, 0, 1, -1}[rng.IntN(4)],
			ByAgent: rng.IntN(2) == 0,
		}
		if rng.IntN(2) == 0 {
			f.Labels = some(labels, 2)
		}
		// Approvals: people's count as reviewer agents' too (Facts.Reviewers),
		// reviewer sessions only as reviewer agents'.
		f.Approvals = rng.IntN(4)
		for i := range f.Approvals {
			f.Reviewers = append(f.Reviewers, fmt.Sprintf("person-%d", i))
		}
		for i := range rng.IntN(4) {
			f.Reviewers = append(f.Reviewers, fmt.Sprintf("octo/reviewer-%d", i))
		}
		return f
	}
	reported := 0
	for n := range pairs {
		saved := lines()
		now := edit(saved)
		if rng.IntN(5) == 0 {
			now = lines()
		}
		if err := now.Validate(); err != nil {
			t.Fatalf("pair %d: new lines don't validate: %v", n, err)
		}
		got := ChangesLines(saved, now)
		if len(got) == 0 {
			t.Fatalf("pair %d: nothing said about valid lines", n)
		}
		if slices.Contains(kinds(got), ChangeLooser) {
			reported++
			if slices.Contains(kinds(got), ChangeNothingLooser) {
				t.Fatalf("pair %d: both looser and nothing looser: %q", n, texts(got))
			}
			continue // it may lean towards "Looser": only a miss is wrong
		}
		// Risky reads only the files (and Partial), and the random pull
		// requests share few files: work each file's answer out once per pair.
		savedRisky, nowRisky := riskyOnce(saved), riskyOnce(now)
		for k := range 60 {
			f := facts()
			if k == 0 && (savedRisky(f) != saved.Risky(f) || nowRisky(f) != now.Risky(f)) {
				t.Fatalf("pair %d: riskyOnce answers differently from Risky for %+v", n, f)
			}
			before, after := saved.Decide(f), now.Decide(f)
			was, is := before.Outcome, after.Outcome
			if strictness(is) < strictness(was) || (after.Allowed && !before.Allowed) {
				t.Fatalf("pair %d: a pull request goes from %q to %q, but ChangesLines says %q\nsaved: %+v\nnow:   %+v\npull request: %+v",
					n, outcomeShort(was), outcomeShort(is), texts(got), saved, now, f)
			}
			if savedRisky(f) && !nowRisky(f) {
				t.Fatalf("pair %d: %v stop counting as risky, but ChangesLines says %q", n, f.Files, texts(got))
			}
		}
	}
	return reported
}

// Unchanged lines never say "Looser", whatever they are.
func TestChangesLinesSameIsNeverLooser(t *testing.T) {
	rng := rand.New(rand.NewPCG(283, 5))
	for _, name := range append(slices.Clone(PresetNames), olderNames...) {
		p, _ := Preset(name)
		if got := ChangesLines(p, clonePolicy(p)); !slices.Equal(kinds(got), []string{ChangeNothingLooser}) {
			t.Errorf("%s: got %q", name, texts(got))
		}
	}
	p := thisRepository()
	for range 50 {
		q := clonePolicy(p)
		rng.Shuffle(len(q.Rules), func(i, j int) { q.Rules[i], q.Rules[j] = q.Rules[j], q.Rules[i] })
		if got := ChangesLines(q, clonePolicy(q)); !slices.Equal(kinds(got), []string{ChangeNothingLooser}) {
			t.Errorf("%+v: got %q", q.Rules, texts(got))
		}
	}
}

// Reviewer agents and people are only partly ordered: a person's approval
// also counts as a reviewer agent's, a reviewer session's not as a
// person's. So fewer people than reviewer agents is looser (one person's
// approval merges under "1 person approves" and not under "2 reviewer
// agents approve", planner on #283), and reviewer agents instead of people
// always are.
func TestChangesLinesReviewersAndPeople(t *testing.T) {
	two := Outcome{Kind: ReviewerAgent, Reviewers: 2}
	saved := Policy{Rules: []Rule{testsRule, {Name: "Big", When: Cond{Labels: []string{"big"}}, Then: two}}, Default: never}
	now := clonePolicy(saved)
	now.Rules[1].Then = person1
	sameTexts(t, "2 reviewer agents → 1 person", ChangesLines(saved, now), []string{
		`Looser: "Big" was 2 reviewer agents, now 1 person.`,
	})
	sameTexts(t, "1 person → 2 reviewer agents", ChangesLines(now, saved), []string{
		`Looser: "Big" was 1 person, now 2 reviewer agents.`,
	})
	// As many people as reviewer agents, or more: stricter.
	more := clonePolicy(now)
	more.Rules[1].Then = Outcome{Kind: People, People: 2}
	sameTexts(t, "2 reviewer agents → 2 people", ChangesLines(saved, more), []string{
		"Nothing gets looser.",
		`Stricter: "Big" was 2 reviewer agents, now 2 people.`,
	})
	for _, c := range []struct {
		now, was         Outcome
		looser, stricter bool
	}{
		{person1, two, true, false},
		{two, person1, true, false},
		{agent, person1, true, false},
		{person1, agent, false, true},
		{Outcome{Kind: People, People: 2}, two, false, true},
		{Outcome{Kind: People, People: 3}, two, false, true},
		{never, person1, false, true},
		{two, agent, false, true},
		{merges, agent, true, false},
	} {
		if looserThan(c.now, c.was) != c.looser || stricterThan(c.now, c.was) != c.stricter {
			t.Errorf("%s instead of %s: looser %v, stricter %v; want %v, %v", outcomeShort(c.now), outcomeShort(c.was),
				looserThan(c.now, c.was), stricterThan(c.now, c.was), c.looser, c.stricter)
		}
	}
}

// The tests line moved to the top is said once, and the line that was first
// isn't called moved because of it.
func TestChangesLinesTestsLineLeftOutOfOrder(t *testing.T) {
	a := Rule{Name: "A", When: Cond{Labels: []string{"a"}}, Then: person1}
	b := Rule{Name: "B", When: Cond{Labels: []string{"b"}}, Then: person1}
	saved := Policy{Rules: []Rule{a, b, testsRule}, Default: never}
	now := Policy{Rules: []Rule{testsRule, b, a}, Default: never}
	sameTexts(t, "tests to the top, a swap", ChangesLines(saved, now), []string{
		"Nothing gets looser.",
		`Moved: "Tests not passing" goes to the top, so failing tests block every pull request.`,
		`Moved: "A" is now line 3 (was line 1).`,
	})
}

// A tests line added at the top uses Start again's sentence.
func TestChangesLinesTestsLineAdded(t *testing.T) {
	saved := Policy{Rules: []Rule{{Name: "A", When: Cond{Labels: []string{"a"}}, Then: person1}}, Default: never}
	now := MoveTestsFirst(saved)
	if !TestsLineFirst(now) || TestsLineFirst(saved) {
		t.Fatal("MoveTestsFirst")
	}
	sameTexts(t, "tests added", ChangesLines(saved, now), []string{
		"Nothing gets looser.",
		`Added: "Tests not passing" goes at the top, so failing tests block every pull request.`,
	})
}

// Two lines swapped: the "Moved:" line names the one the person dragged.
func TestChangesLinesNamesTheDraggedLine(t *testing.T) {
	a := Rule{Name: "A", When: Cond{Labels: []string{"a"}}, Then: person1}
	b := Rule{Name: "B", When: Cond{Labels: []string{"b"}}, Then: person1}
	saved := Policy{Rules: []Rule{a, b}, Default: never}
	now := Policy{Rules: []Rule{b, a}, Default: never}
	sameTexts(t, "A dragged down", ChangesLines(saved, now, 1), []string{
		"Nothing gets looser.",
		`Moved: "A" is now line 2 (was line 1).`,
	})
	sameTexts(t, "B dragged up", ChangesLines(saved, now, 0), []string{
		"Nothing gets looser.",
		`Moved: "B" is now line 1 (was line 2).`,
	})
}

// #1234: a saved line that goes is named once, with the loosest outcome its
// pull requests can now get, new lines included.
func TestChangesLinesGoneLoosest(t *testing.T) {
	a := Rule{Name: "A", When: Cond{Labels: []string{"a"}}, Then: never}
	small := Rule{Name: "Small", When: Cond{Labels: []string{"a"}, MaxLines: 10}, Then: agent}
	few := Rule{Name: "Few", When: Cond{Labels: []string{"a"}, MaxFiles: 3}, Then: merges}
	saved := Policy{Rules: []Rule{a}, Default: person1}
	now := Policy{Rules: []Rule{small, few}, Default: person1}
	var goes []string
	for _, c := range ChangesLines(saved, now) {
		if c.Kind == ChangeLooser && strings.Contains(c.Text, `line 1 "A"`) {
			goes = append(goes, c.Text)
		}
	}
	want := `Looser: line 1 "A" (has the label a: nobody merges it) goes; those pull requests can now get: the agent merges it.`
	if len(goes) != 1 || goes[0] != want {
		t.Errorf("got %q, want %q once", goes, want)
	}
}

// Adding a trusted reviewer account is looser (its approval now counts),
// removing one stricter; case and spaces around a login don't count as a
// change. ChangesLines lists them (ReviewChanges doesn't: it is
// review.other_person only).
func TestReviewersChanges(t *testing.T) {
	saved := Policy{Reviewers: []string{"coderabbitai[bot]"}}
	if c := ReviewersChanges(saved, Policy{Reviewers: []string{" CodeRabbitAI[bot] "}}); c != nil {
		t.Fatalf("same account, other case: %+v", c)
	}
	now := Policy{Reviewers: []string{"coderabbitai[bot]", "octo", "bot-b"}}
	c := ReviewersChanges(saved, now)
	if len(c) != 1 || c[0].Kind != ChangeLooser || c[0].Text != "Looser: an approval from octo and bot-b now counts as a reviewer agent's." {
		t.Fatalf("added: %+v", c)
	}
	c = ReviewersChanges(now, Policy{})
	if len(c) != 1 || c[0].Kind != ChangeStricter || c[0].Text != "Stricter: an approval from coderabbitai[bot], octo and bot-b no longer counts as a reviewer agent's." {
		t.Fatalf("removed: %+v", c)
	}
	c = ReviewersChanges(saved, Policy{Reviewers: []string{"octo"}})
	if len(c) != 2 || c[0].Kind != ChangeLooser || c[1].Kind != ChangeStricter {
		t.Fatalf("swapped: %+v", c)
	}
	if c := ReviewChanges(Policy{Review: Review{OtherPerson: true}}, Policy{Reviewers: []string{"octo"}}); len(c) != 1 || c[0].Kind != ChangeLooser || strings.Contains(c[0].Text, "octo") {
		t.Fatalf("ReviewChanges: %+v", c)
	}
	// ChangesLines: an added account is looser (never "Nothing gets
	// looser."), a removed one stricter.
	base := Policy{Default: Outcome{Kind: People, People: 1}, Reviewers: []string{"coderabbitai[bot]"}}
	next := base
	next.Reviewers = []string{"octo"}
	c = ChangesLines(base, next)
	var looser, stricter []string
	for _, x := range c {
		switch x.Kind {
		case ChangeLooser:
			looser = append(looser, x.Text)
		case ChangeStricter:
			stricter = append(stricter, x.Text)
		case ChangeNothingLooser:
			t.Fatalf("ChangesLines says nothing gets looser: %+v", c)
		}
	}
	if len(looser) != 1 || looser[0] != "Looser: an approval from octo now counts as a reviewer agent's." ||
		len(stricter) != 1 || stricter[0] != "Stricter: an approval from coderabbitai[bot] no longer counts as a reviewer agent's." {
		t.Fatalf("ChangesLines: %+v", c)
	}
}

// A line going from @risky to the presets' patterns, or back, changes
// nothing (#204).
func TestChangesLinesRiskyMarker(t *testing.T) {
	t.Parallel()
	marked := Default()
	spelt := marked.WithRiskyFiles(nil)
	for name, pair := range map[string][2]Policy{"marker to patterns": {marked, spelt}, "patterns to marker": {spelt, marked}} {
		for _, c := range ChangesLines(pair[0], pair[1]) {
			if c.Kind != ChangeNothingLooser {
				t.Errorf("%s: %q", name, c.Text)
			}
		}
	}
}

// With an Origin every "Looser:" line says which side each part comes from:
// a line that goes, a new line, and "was …, now …" (#2707).
func TestChangesLinesFromNamesBothSides(t *testing.T) {
	t.Parallel()
	o := Origin{Was: "project Client X", Now: "organization fabrikam"}
	p := onlyDocs()

	// A line that goes.
	q := clonePolicy(p)
	q.Rules = slices.Delete(q.Rules, 1, 2)
	sameTexts(t, "line goes", ChangesLinesFrom(p, q, o), []string{
		`Looser: line 2 "Risky files" (changes **/auth/** or .github/**: 1 person approves) (from project Client X) goes; those pull requests can now get: the agent merges it (from organization fabrikam).`,
	})

	// A new line.
	saved := clonePolicy(p)
	saved.Rules = slices.Delete(saved.Rules, 4, 5)
	got := ChangesLinesFrom(saved, p, o)
	found := false
	for _, c := range got {
		if c.Kind == ChangeLooser && strings.HasPrefix(c.Text, `Looser: new line "Docs" (`) {
			found = true
			if !strings.Contains(c.Text, ") (from organization fabrikam); those pull requests got ") || !strings.HasSuffix(c.Text, " (from project Client X) before.") {
				t.Errorf("new line: %q", c.Text)
			}
		}
	}
	if !found {
		t.Errorf("no new-line sentence in %v", got)
	}

	// A pattern no line lists any more names both sides.
	b := onlyDocs()
	b.Default = person1
	b.Rules = append(b.Rules, Rule{Name: "Billing", When: Cond{Touches: []string{"src/billing.go"}}, Then: person1})
	r := clonePolicy(b)
	r.Rules = r.Rules[:len(r.Rules)-1]
	var riskyGone string
	for _, c := range ChangesLinesFrom(b, r, o) {
		if strings.HasPrefix(c.Text, "Looser: no line lists") {
			riskyGone = c.Text
		}
	}
	if !strings.Contains(riskyGone, " (listed in the rules from project Client X, not in the rules from organization fabrikam), so those files no longer count as risky.") {
		t.Errorf("risky list: %q", riskyGone)
	}

	// A line that now checks something else names the old condition's side.
	wasCond := Policy{Default: agent, Rules: []Rule{{Name: "Billing", When: Cond{Touches: []string{"src/billing/**"}}, Then: person1}}}
	nowCond := clonePolicy(wasCond)
	nowCond.Rules[0].When = Cond{Touches: []string{"src/billing/x.go"}}
	var checks string
	for _, c := range ChangesLinesFrom(wasCond, nowCond, o) {
		if c.Kind == ChangeLooser && strings.Contains(c.Text, " now checks ") {
			checks = c.Text
		}
	}
	if want := `Looser: "Billing" now checks changes src/billing/x.go (was changes src/billing/** (from project Client X)); pull requests it no longer matches can now get: `; !strings.HasPrefix(checks, want) || !strings.HasSuffix(checks, " (from organization fabrikam).") {
		t.Errorf("now checks: %q", checks)
	}

	// A newly trusted reviewer names the level of the reviewer list, not
	// Now's; with no such level it names none rather than a wrong one.
	rb, ra := Policy{Default: person1}, Policy{Default: person1, Reviewers: []string{"rev-bot"}}
	for _, tc := range []struct {
		o    Origin
		want string
	}{
		{Origin{Was: "project Client X", Now: "project Mobile app", Reviewers: "organization fabrikam"}, "Looser: an approval from rev-bot now counts as a reviewer agent's (from organization fabrikam)."},
		{Origin{Was: "project Client X", Now: "project Mobile app"}, "Looser: an approval from rev-bot now counts as a reviewer agent's."},
	} {
		sameTexts(t, "reviewers from "+tc.o.Reviewers, ChangesLinesFrom(rb, ra, tc.o), []string{tc.want})
	}

	// Without an origin the lines are as before.
	sameTexts(t, "no origin", ChangesLinesFrom(p, q, Origin{}), []string{
		`Looser: line 2 "Risky files" (changes **/auth/** or .github/**: 1 person approves) goes; those pull requests can now get: the agent merges it.`,
	})
}

// #3060: from every preset, keeping only the tests line and letting the
// agent merge anything else names every saved line, and "Everything else",
// whose pull requests now get a looser outcome, each in its own "Looser:"
// line; none of them is only "Removed:".
func TestChangesLinesEveryLooserLineNamed(t *testing.T) {
	t.Parallel()

	merges := Outcome{Kind: AgentMerges}
	for _, name := range PresetNames {
		saved, ok := Preset(name)
		if !ok {
			t.Fatalf("no preset %s", name)
		}
		now := saved
		now.Rules = nil
		for _, r := range saved.Rules {
			if isTestsLine(r) {
				now.Rules = append(now.Rules, r)
				break
			}
		}
		now.Default = merges
		got := ChangesLines(saved, now)
		var looser, removed []string
		for _, c := range got {
			switch c.Kind {
			case ChangeLooser:
				looser = append(looser, c.Text)
			case ChangeRemoved:
				removed = append(removed, c.Text)
			}
		}
		named := func(list []string, what string) bool {
			return slices.ContainsFunc(list, func(s string) bool { return strings.Contains(s, what) })
		}
		for i, r := range saved.Rules {
			if isTestsLine(r) || !looserThan(merges, r.Then.normalize()) {
				continue
			}
			label := savedLabel(saved, i) + " ("
			if !named(looser, label) {
				t.Errorf("%s: %s gets looser but has no \"Looser:\" line:\n%s", name, savedLabel(saved, i), strings.Join(texts(got), "\n"))
			}
			if named(removed, label) {
				t.Errorf("%s: %s is listed only as removed", name, savedLabel(saved, i))
			}
		}
		if looserThan(merges, saved.Default.normalize()) && !named(looser, `"Everything else" was `+outcomeNoun(saved.Default.normalize())) {
			t.Errorf("%s: \"Everything else\" gets looser but has no \"Looser:\" line:\n%s", name, strings.Join(texts(got), "\n"))
		}
	}
}

// "Needs no tests" comes first among the "Looser:" lines (trust design,
// section 8), above lines that loosen an outcome and every other kind.
func TestChangesLinesNoTestsFirst(t *testing.T) {
	t.Parallel()
	saved := onlyDocs()
	saved.AgentChecks = true
	now := clonePolicy(saved)
	now.Default = merges
	now.Rules[1].Then = agent
	now.AgentChecks = false
	now.Reviewers = []string{"octo"}
	now.NeedsNoTests = []string{"docs/**"}
	got := ChangesLines(saved, now)
	var looser []string
	for _, c := range got {
		if c.Kind == ChangeLooser {
			looser = append(looser, c.Text)
		}
	}
	if len(looser) < 4 {
		t.Fatalf("want every looser line, got:\n%s", strings.Join(texts(got), "\n"))
	}
	if want := "Looser: changes in these paths may merge with no tests: docs/**."; looser[0] != want {
		t.Errorf("first looser line = %q, want %q; all:\n%s", looser[0], want, strings.Join(looser, "\n"))
	}
	if got[0].Text != looser[0] {
		t.Errorf("the no-tests line isn't first: %q", got[0].Text)
	}
}
