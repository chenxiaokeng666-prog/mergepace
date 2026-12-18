package mergerule

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// Found entries join the "Risky files" line of rules from the three
// questions and RiskyPaths, and never change the policy they came from.
func TestWithFoundJoinsTheRiskyLine(t *testing.T) {
	p := Default()
	if _, _, ok := ReadBack(p); !ok {
		t.Fatal("the default rules should read back as the three questions")
	}
	before := slices.Clone(p.Rules[1].When.Touches)
	f := Facts{Files: []string{"ledger/books.go"}, CI: Passing, Lines: 10}
	if d := p.Decide(f); d.Name == LineRisky {
		t.Fatalf("ledger/books.go is risky before anything is found: %+v", d)
	}
	got := p.WithFound([]string{"ledger/**", "CODEOWNERS"})
	if d := got.Decide(f); d.Name != LineRisky || d.Outcome != p.Rules[1].Then.normalize() {
		t.Errorf("found entry: decided %+v, want the Risky files line", d)
	}
	if !got.Risky(f) || !slices.Contains(got.RiskyPaths(), "ledger/**") {
		t.Errorf("RiskyPaths %v lacks the found entry", got.RiskyPaths())
	}
	if !slices.Equal(p.Rules[1].When.Touches, before) || len(p.Found) != 0 {
		t.Error("WithFound changed the policy it was given")
	}
	// Still the three questions, with the found entries as risky files.
	if a, _, ok := ReadBack(got); !ok || !slices.Contains(a.RiskyFiles, "ledger/**") {
		t.Errorf("read back: %v %+v", ok, a)
	}
	// Patterns already there (ignoring case) aren't added again.
	again := got.WithFound([]string{"LEDGER/**", before[0]})
	if len(again.Rules[1].When.Touches) != len(got.Rules[1].When.Touches) || len(again.Found) != len(got.Found) {
		t.Errorf("added again: %v", again.Rules[1].When.Touches)
	}
	if same := p.WithFound(nil); len(same.Found) != 0 || !slices.Equal(same.Rules[1].When.Touches, before) {
		t.Error("nothing found changed the rules")
	}
}

// Lines written by hand keep their own patterns (adding to a "touches" line
// whose outcome lets agents merge would loosen it), but the risky-files
// list in force (tiers, strong reviews) has the found entries.
func TestWithFoundKeepsHandWrittenLines(t *testing.T) {
	p := Policy{
		Rules:   []Rule{{Name: "Web", When: Cond{Touches: []string{"web/**"}}, Then: Outcome{Kind: AgentMerges}}},
		Default: Outcome{Kind: People, People: 1},
	}
	got := p.WithFound([]string{"ledger/**"})
	if !slices.Equal(got.Rules[0].When.Touches, []string{"web/**"}) {
		t.Errorf("a hand-written line changed: %v", got.Rules[0].When.Touches)
	}
	f := Facts{Files: []string{"ledger/books.go"}, CI: Passing}
	if d := got.Decide(f); d.Outcome.Kind != People {
		t.Errorf("decided %+v, want the default (people)", d)
	}
	if !got.Risky(f) {
		t.Error("the risky-files list in force lacks the found entry")
	}
}

// Found entries never loosen a decision: when "Risky files" is looser than
// "Anything else" (the questions allow it), they stay out of the line and
// the files fall through to "Anything else", while the risky-files list in
// force (tiers, strong reviews) still has them. "**" (found entries that
// can't be read) is no exception.
func TestWithFoundNeverLoosens(t *testing.T) {
	cases := []struct {
		name        string
		risky, rest Outcome
	}{
		{"risky to a reviewer agent, the rest to people", Outcome{Kind: ReviewerAgent}, Outcome{Kind: People, People: 2}},
		{"risky to 1 person, the rest to 3 people", Outcome{Kind: People, People: 1}, Outcome{Kind: People, People: 3}},
	}
	for _, c := range cases {
		for _, found := range [][]string{{"src/**"}, {"**"}} {
			p := Answers{AgentsMerge: MergeNothing, Rest: c.rest, Risky: c.risky, RiskyFiles: []string{"**/migrations/**"}}.Lines()
			f := Facts{Files: []string{"src/app.go"}, CI: Passing, Lines: 10}
			before := p.Decide(f)
			got := p.WithFound(found)
			after := got.Decide(f)
			if after.Outcome != before.Outcome || after.Outcome != c.rest.normalize() {
				t.Errorf("%s, found %v: decided %+v, before %+v; want %+v", c.name, found, after.Outcome, before.Outcome, c.rest)
			}
			if !slices.Equal(got.Rules[1].When.Touches, p.Rules[1].When.Touches) {
				t.Errorf("%s, found %v: the Risky files line changed: %v", c.name, found, got.Rules[1].When.Touches)
			}
			if !got.Risky(f) {
				t.Errorf("%s, found %v: the risky-files list in force lacks the found entry", c.name, found)
			}
		}
	}
	// As strict as "Anything else": the line takes them.
	p := Answers{AgentsMerge: MergeNothing, Rest: Outcome{Kind: People, People: 2}, Risky: Outcome{Kind: People, People: 2}, RiskyFiles: []string{"**/migrations/**"}}.Lines()
	if got := p.WithFound([]string{"src/**"}); !slices.Contains(got.Rules[1].When.Touches, "src/**") {
		t.Errorf("an equally strict Risky files line lacks the found entry: %v", got.Rules[1].When.Touches)
	}
}

// #1896: a found entry in a docs folder (docs/conf.py) never merges under
// the "Docs" line, even when "Risky files" is looser than "Anything else"
// and the found entries stay out of that line: it needs the stricter of
// the two.
func TestFoundDocsCodeNeverMergesAsDocs(t *testing.T) {
	t.Parallel()
	saved := []string{"**/migrations/**"} // a saved list without docs code
	p := Answers{AgentsMerge: MergeOnlyDocs, Rest: Outcome{Kind: People, People: 1}, Risky: Outcome{Kind: ReviewerAgent}, RiskyFiles: saved}.Lines()
	got := p.WithFound([]string{"**/docs/conf.py"})
	f := Facts{Files: []string{"docs/conf.py"}, CI: Passing, Lines: 5, Reviewers: []string{"reviewer-1"}}
	d := got.Decide(f)
	if d.Allowed || d.Outcome != (Outcome{Kind: People, People: 1}) || d.Name == LineDocs {
		t.Errorf("docs/conf.py: decided %+v, want 1 person (Anything else)", d)
	}
	// Not on the Risky files line (the presets' list has it already, so
	// it isn't found again): the reason says what it is (#1859).
	if !strings.Contains(d.Why, "docs/conf.py is code in a docs folder") || d.Needs == "" {
		t.Errorf("docs/conf.py: reason %q, next step %q", d.Why, d.Needs)
	}
}

// #1913: under "Small changes", a found entry (go.mod under a saved list
// that leaves it out) or code in a docs folder never merges under the
// "Small change" line, even when "Risky files" is looser than "Anything
// else": it needs the stricter of the two, and the reason names the file.
// Other paths the person left out of the list still merge as small.
func TestFoundNeverMergesAsSmall(t *testing.T) {
	t.Parallel()
	saved := []string{"**/migrations/**"} // trimmed on purpose
	p := Answers{AgentsMerge: MergeSmall, Rest: Outcome{Kind: People, People: 1}, Risky: Outcome{Kind: ReviewerAgent}, RiskyFiles: saved}.Lines()
	got := p.WithFound([]string{"go.mod"})
	if !slices.Equal(got.Rules[1].When.Touches, saved) {
		t.Errorf("the saved list changed: %v", got.Rules[1].When.Touches)
	}
	// The reason names the file and why it is risky: go.mod is found;
	// docs/conf.py, on neither the Risky files line nor the found list, is
	// code in a docs folder (#1859).
	for file, why := range map[string]string{"go.mod": "is a risky file", "docs/conf.py": "is code in a docs folder", "docs/site/app.js": "is code in a docs folder"} {
		f := Facts{Files: []string{"web/app.go", file}, CI: Passing, Lines: 5, Reviewers: []string{"reviewer-1"}}
		d := got.Decide(f)
		if d.Allowed || d.Outcome != (Outcome{Kind: People, People: 1}) || d.Name == LineSmall {
			t.Errorf("%s: decided %+v, want 1 person (Anything else)", file, d)
		}
		if !strings.Contains(d.Why, file+" "+why) || !strings.Contains(d.Why, LineSmall) || d.Needs == "" {
			t.Errorf("%s: reason %q, next step %q", file, d.Why, d.Needs)
		}
	}
	// Docs code on the Risky files line is "a risky file" there.
	listed := Answers{AgentsMerge: MergeSmall, Rest: Outcome{Kind: People, People: 1}, Risky: Outcome{Kind: ReviewerAgent}, RiskyFiles: []string{"**/docs/conf.py"}}.Lines()
	if d := listed.Decide(Facts{Files: []string{"docs/conf.py"}, CI: Passing, Lines: 5}); d.Name != LineRisky {
		t.Errorf("docs/conf.py on the line: decided %+v, want the Risky files line", d)
	}
	// Risky files stricter than Anything else: what Risky files asks.
	strict := Answers{AgentsMerge: MergeSmall, Rest: Outcome{Kind: ReviewerAgent}, Risky: Outcome{Kind: People, People: 2}, RiskyFiles: saved}.Lines()
	f := Facts{Files: []string{"docs/conf.py"}, CI: Passing, Lines: 5}
	if d := strict.Decide(f); d.Outcome != (Outcome{Kind: People, People: 2}) || d.Name != LineRisky {
		t.Errorf("docs/conf.py, strict risky: decided %+v, want the Risky files line", d)
	}
	// A path left out of the saved list, neither found nor docs code,
	// still merges as a small change.
	for _, pol := range []Policy{p, got} {
		f := Facts{Files: []string{"auth/login.go"}, CI: Passing, Lines: 5}
		if d := pol.Decide(f); !d.Allowed || d.Name != LineSmall {
			t.Errorf("auth/login.go: decided %+v, want the Small change line", d)
		}
	}
}

// #1896, #1913, for every answer set and preset: a found entry, or code in
// a docs folder, needs the stricter of "Risky files" and "Anything else"
// (fixed expected outcomes worked out from the answers, not from Decide),
// never merges under the "Docs" or "Small change" line, and a found entry
// is never looser than without it; plain docs still merge as docs, and
// other files decide as before. Docs code is risky with or without found
// entries (it is on the presets' list), so for it the comparison with the
// rules before WithFound only shows that found entries change nothing.
func TestFoundDocsCodeEveryAnswerSet(t *testing.T) {
	t.Parallel()
	answers := []Outcome{{Kind: ReviewerAgent}, {Kind: People, People: 1}, {Kind: People, People: 3}}
	var sets []Policy
	for _, m := range []string{MergeNothing, MergeOnlyDocs, MergeSmall, MergeEverything} {
		for _, rest := range answers {
			for _, risky := range answers {
				for _, list := range [][]string{{"**/migrations/**"}, Sensitive} {
					sets = append(sets, Answers{AgentsMerge: m, Rest: rest, Risky: risky, RiskyFiles: list}.Lines())
				}
			}
		}
	}
	for _, name := range PresetNames {
		sets = append(sets, mustPreset(name))
	}
	found := []string{"**/docs/conf.py", "ledger/**"}
	risky := []Facts{
		{Files: []string{"docs/conf.py"}, CI: Passing, Lines: 5},
		{Files: []string{"ledger/books.go"}, CI: Passing, Lines: 5},
	}
	others := []Facts{
		{Files: []string{"docs/guide.md"}, CI: Passing, Lines: 5},
		{Files: []string{"web/app.go"}, CI: Passing, Lines: 5},
		{Files: []string{"auth/login.go"}, CI: Passing, Lines: 5},
		{Files: []string{"docs/guide.md", "README.md"}, CI: Passing, Lines: 900},
		{Files: []string{"db/migrations/1.sql"}, CI: Passing, Lines: 5},
		{Files: []string{"docs/conf.py"}, CI: NotPassing, Lines: 5},
	}
	for _, p := range sets {
		a, _, ok := ReadBack(p)
		if !ok {
			t.Fatalf("%+v doesn't read back", p.Rules)
		}
		set := fmt.Sprintf("%s, rest %+v, risky %+v, %d risky files", a.AgentsMerge, a.Rest, a.Risky, len(a.RiskyFiles))
		got := p.WithFound(found)
		for _, f := range risky {
			// The fixed expectation: what "Risky files" asks for a file
			// on the saved list itself; the stricter of it and
			// "Anything else" otherwise.
			want := a.Risky
			if a.AgentsMerge != MergeEverything && !anyFold(a.RiskyFiles, f.Files[0]) {
				want = Stricter(a.Risky, a.Rest)
			}
			before, after := p.Decide(f), got.Decide(f)
			if after.Outcome != want.normalize() || !atLeastAsStrict(after.Outcome, before.Outcome) || after.Name == LineDocs || after.Name == LineSmall {
				t.Errorf("%s: %v decided %+v (before %+v), want %+v", set, f.Files, after, before.Outcome, want)
			}
		}
		for _, f := range others {
			if b, g := p.Decide(f), got.Decide(f); g.Outcome != b.Outcome || g.Rule != b.Rule {
				t.Errorf("%s, %v: decided %+v, before %+v", set, f.Files, g, b)
			}
		}
	}
}

// #1859: found entries can take the "Risky files" line past MaxPatterns
// (only checked when rules are saved); decisions stay right: the saved
// patterns and the found ones get the line, other files the default.
func TestWithFoundPastMaxPatterns(t *testing.T) {
	t.Parallel()
	saved := make([]string, MaxPatterns)
	for i := range saved {
		saved[i] = fmt.Sprintf("area%d/**", i)
	}
	p := Answers{AgentsMerge: MergeNothing, Rest: Outcome{Kind: People, People: 1}, Risky: Outcome{Kind: People, People: 2}, RiskyFiles: saved}.Lines()
	if err := p.Validate(); err != nil {
		t.Fatalf("a list at the limit: %v", err)
	}
	got := p.WithFound([]string{"ledger/**", "**/go.mod"})
	if n := len(got.Rules[1].When.Touches); n != MaxPatterns+2 {
		t.Fatalf("Risky files line has %d patterns, want %d", n, MaxPatterns+2)
	}
	risky, rest := Outcome{Kind: People, People: 2}, Outcome{Kind: People, People: 1}
	for file, want := range map[string]Outcome{
		"area0/a.go": risky, fmt.Sprintf("area%d/a.go", MaxPatterns-1): risky,
		"ledger/books.go": risky, "go.mod": risky, "web/app.go": rest,
	} {
		d := got.Decide(Facts{Files: []string{file}, CI: Passing, Lines: 5, Approvals: 1})
		if d.Outcome != want || d.Allowed != (want == rest) {
			t.Errorf("%s: decided %+v, want %+v", file, d, want)
		}
	}
}

// Found entries on a line with @risky (#204): those the presets' list
// already has aren't added again, others are, and the marker is never
// taken as a found entry.
func TestWithFoundOnTheMarker(t *testing.T) {
	t.Parallel()
	p := Default()
	got := p.WithFound([]string{"**/GO.MOD", "ledger/**", RiskyMarker})
	if want := []string{RiskyMarker, "ledger/**"}; !slices.Equal(got.Rules[1].When.Touches, want) {
		t.Errorf("line touches %v, want %v", got.Rules[1].When.Touches, want)
	}
	if !slices.Equal(got.Found, []string{"ledger/**"}) {
		t.Errorf("found %v", got.Found)
	}
}
