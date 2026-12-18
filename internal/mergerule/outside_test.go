package mergerule

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// outside_paths (#1026, docs/design/trust, section 3): holds when the pull
// request changes files outside its task's Paths, never without a task,
// and always (fail closed) when the Paths can't be read or the file list
// was cut.
func TestOutsidePathsCondition(t *testing.T) {
	t.Parallel()
	c := Cond{OutsidePaths: true}
	for _, tc := range []struct {
		name string
		f    Facts
		want bool
		why  string
	}{
		{"no task", Facts{Files: []string{"a.go"}, Outside: []string{"a.go"}}, false, "it names no task"},
		{"no task, list cut", Facts{Files: []string{"a.go"}, Partial: true}, false, "it names no task"},
		{"inside", Facts{Task: "#7", Files: []string{"a.go"}}, false, "every changed file is inside #7's Paths"},
		{"outside", Facts{Task: "#7", Files: []string{"a.go"}, Outside: []string{"a.go"}}, true, ""},
		{"Paths unread", Facts{Task: "#7", Files: []string{"a.go"}, OutsideUnread: true}, true, ""},
		{"list cut", Facts{Task: "#7", Files: []string{"a.go"}, Partial: true}, true, ""},
	} {
		ok, why := c.Match(tc.f)
		if ok != tc.want || why != tc.why {
			t.Errorf("%s: got %v %q, want %v %q", tc.name, ok, why, tc.want, tc.why)
		}
	}
	if got := c.Describe(); got != "If it changes files outside its task's Paths" {
		t.Errorf("describe: %q", got)
	}
	if got := condText(c); got != "changes files outside its task's Paths" {
		t.Errorf("condText: %q", got)
	}
	// Only a line that sets it implies it.
	if implies(Cond{MaxLines: 10}, c) || !implies(Cond{OutsidePaths: true, MaxLines: 10}, c) {
		t.Error("implies doesn't know outside_paths")
	}
}

// The ready-made sets that let agents merge send such pull requests to a
// reviewer agent, right after the risky-files and alert lines; people_approve
// is unchanged.
func TestOutsidePathsPresets(t *testing.T) {
	t.Parallel()
	reviewer := Outcome{Kind: ReviewerAgent}
	for _, name := range []string{"small_changes", "tests_pass", "only_docs"} {
		p := mustPreset(name)
		if len(p.Rules) < 4 || !sameCond(p.Rules[3].When, Cond{OutsidePaths: true}) || p.Rules[3].Then.normalize() != reviewer || p.Rules[3].Name != LineOutside {
			t.Errorf("%s: line 4 is %+v", name, p.Rules)
		}
		if n := slices.IndexFunc(p.Rules, func(r Rule) bool { return r.When.OutsidePaths }); n != 3 {
			t.Errorf("%s: outside line at %d", name, n)
		}
		// Never "agent merges", whatever else the pull request is.
		f := Facts{Number: 1, Head: "h", Task: "#3", Files: []string{"docs/a.md"}, Outside: []string{"docs/a.md"}, Lines: 1, CI: Passing, ByAgent: true}
		if d := p.Decide(f); d.Allowed || d.Outcome.Kind != ReviewerAgent || d.Rule != 4 {
			t.Errorf("%s: outside docs: %+v", name, d)
		}
		// Risky files and open alerts still get what they asked before.
		f.Files, f.Outside = []string{".github/workflows/ci.yml"}, []string{".github/workflows/ci.yml"}
		if d := p.Decide(f); d.Outcome.Kind != People || d.Rule != 2 {
			t.Errorf("%s: outside and risky: %+v", name, d)
		}
		f.Files, f.Outside, f.Alerts = []string{"a.go"}, []string{"a.go"}, 1
		if d := p.Decide(f); d.Outcome.Kind != People || d.Rule != 3 {
			t.Errorf("%s: outside with an alert: %+v", name, d)
		}
	}
	if slices.ContainsFunc(mustPreset("people_approve").Rules, func(r Rule) bool { return r.When.OutsidePaths }) {
		t.Error("people_approve gained the outside line")
	}
	// The older names keep their frozen lines.
	for _, name := range olderNames {
		if slices.ContainsFunc(mustPreset(name).Rules, func(r Rule) bool { return r.When.OutsidePaths }) {
			t.Errorf("%s gained the outside line", name)
		}
	}
}

// withoutOutside is p without its "Outside its task's Paths" lines: the
// lines the answers made before #1026.
func withoutOutside(p Policy) Policy {
	p.Rules = slices.DeleteFunc(slices.Clone(p.Rules), func(r Rule) bool { return r.When.OutsidePaths })
	return p
}

// Lines saved from the answers before the outside line existed keep
// exactly what was saved and still read back as the same answers; saving
// them again adds the line, which never makes anything looser.
func TestOutsidePathsOlderLinesReadBack(t *testing.T) {
	t.Parallel()
	for _, a := range []Answers{
		{MergeOnlyDocs, agent, person1, risky},
		{MergeSmall, people3, agent, risky},
		{MergeEverything, Outcome{}, person1, risky},
		{MergeOnlyDocs, person1, people3, risky},
	} {
		now := a.Lines()
		old := withoutOutside(now)
		if len(old.Rules) != len(now.Rules)-1 {
			t.Fatalf("%+v: no outside line in %+v", a, now.Rules)
		}
		for what, p := range map[string]Policy{"with": now, "without": old} {
			got, same, ok := ReadBack(p)
			if !ok || len(same) != 0 || !reflect.DeepEqual(got, a) {
				t.Errorf("%+v %s: read back %+v %v %v", a, what, got, same, ok)
			}
		}
		for _, c := range ChangesLines(old, now) {
			if c.Kind == ChangeLooser {
				t.Errorf("%+v: adding the line is looser: %s", a, c.Text)
			}
		}
		if !slices.Contains(kinds(ChangesLines(old, now)), ChangeAdded) {
			t.Errorf("%+v: no Added line", a)
		}
	}
	// An outside line asking less than "Anything else" isn't the answers'
	// line: "your own rules".
	p := Answers{MergeOnlyDocs, people3, person1, risky}.Lines()
	p.Rules[3].Then = agent
	if _, _, ok := ReadBack(p); ok {
		t.Error("a looser outside line reads back as the answers")
	}
	// Under "Nothing" a line that gives what "Anything else" gives changes
	// nothing.
	p = Answers{MergeNothing, agent, person1, risky}.Lines()
	p.Rules = append(p.Rules, Rule{When: Cond{OutsidePaths: true}, Then: agent})
	if a, same, ok := ReadBack(p); !ok || a.AgentsMerge != MergeNothing || !slices.Equal(same, []int{3}) {
		t.Errorf("nothing: %+v %v %v", a, same, ok)
	}
}

// Risky docs files still never merge as docs with the Docs line moved one
// down (#1896), and a found entry never merges as a small change (#1913).
func TestOutsidePathsRiskyDocsStillHeld(t *testing.T) {
	t.Parallel()
	p := Default()
	d := p.Decide(Facts{Number: 1, Head: "h", Files: []string{"docs/conf.py"}, Lines: 1, CI: Passing, ByAgent: true})
	if d.Allowed || d.Outcome.Kind != People {
		t.Errorf("docs/conf.py: %+v", d)
	}
	small := mustPreset("small_changes").WithFound([]string{"tools/gen.sh"})
	d = small.Decide(Facts{Number: 1, Head: "h", Files: []string{"tools/gen.sh"}, Lines: 1, CI: Passing, ByAgent: true})
	if d.Allowed || d.Outcome.Kind == AgentMerges {
		t.Errorf("found entry: %+v", d)
	}
}

// The decision names the files outside the task's Paths, at most 10, or
// says why it can't.
func TestOutsidePathsWhyListsFiles(t *testing.T) {
	t.Parallel()
	p := Default()
	var files []string
	for i := range 12 {
		files = append(files, fmt.Sprintf("web/f%02d.go", i))
	}
	f := Facts{Number: 1, Head: "h", Task: "#9", Files: files, Outside: files, Lines: 10, CI: Passing, ByAgent: true}
	d := p.Decide(f)
	want := "Outside #9's Paths: " + strings.Join(files[:10], ", ") + " and 2 more."
	if !strings.Contains(d.Why, want) || d.Rule != 4 {
		t.Errorf("why: %q", d.Why)
	}
	f.Outside, f.OutsideUnread = nil, true
	if d := p.Decide(f); !strings.Contains(d.Why, "Can't tell which files are outside #9's Paths just now.") {
		t.Errorf("unread: %q", d.Why)
	}
	// A cut list is risky first in the ready-made sets: a line of one's own.
	own := Policy{Rules: []Rule{{Name: "Outside", When: Cond{OutsidePaths: true}, Then: agent}}, Default: merges}
	f.OutsideUnread, f.Partial = false, true
	if d := own.Decide(f); !strings.Contains(d.Why, "Not every changed file could be listed, so some may be outside #9's Paths.") {
		t.Errorf("partial: %q", d.Why)
	}
	// Another line deciding says nothing about the task's Paths.
	f.Partial, f.Outside, f.CI = false, files, NotPassing
	if d := p.Decide(f); strings.Contains(d.Why, "Paths") {
		t.Errorf("tests line: %q", d.Why)
	}
}

// .mergepace.yml and saved rules write it as outside_paths.
func TestOutsidePathsYAML(t *testing.T) {
	t.Parallel()
	var p Policy
	src := "rules:\n  - name: Outside\n    when: {outside_paths: true}\n    then: {kind: people, people: 1}\ndefault: {kind: agent_merges}\n"
	if err := yaml.Unmarshal([]byte(src), &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Rules) != 1 || !p.Rules[0].When.OutsidePaths || p.Validate() != nil {
		t.Fatalf("read: %+v", p)
	}
	out, err := yaml.Marshal(Cond{OutsidePaths: true})
	if err != nil || strings.TrimSpace(string(out)) != "outside_paths: true" {
		t.Errorf("write: %q %v", out, err)
	}
}
