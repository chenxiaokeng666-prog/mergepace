package dispatch

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

// Rules lists every Rule constant once, so the role texts' test
// (internal/prompts) covers each rule a start can carry.
func TestRulesListsEveryRule(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "decide.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	declared := map[string]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		vs, ok := n.(*ast.ValueSpec)
		if !ok || vs.Type == nil {
			return true
		}
		if id, ok := vs.Type.(*ast.Ident); !ok || id.Name != "Rule" {
			return true
		}
		for _, v := range vs.Values {
			if lit, ok := v.(*ast.BasicLit); ok {
				declared[strings.Trim(lit.Value, `"`)] = true
			}
		}
		return true
	})
	if len(declared) == 0 {
		t.Fatal("found no Rule constants in decide.go")
	}
	listed := map[string]bool{}
	for _, r := range Rules() {
		if listed[string(r.Rule)] {
			t.Errorf("rule %s is listed twice", r.Rule)
		}
		listed[string(r.Rule)] = true
		if r.Role != RoleBuilder && r.Role != RoleReviewer && r.Role != RolePlanner && r.Role != RoleImprover && r.Role != RoleQA && r.Role != RoleSecurity && r.Role != RoleTriage {
			t.Errorf("rule %s has role %q", r.Rule, r.Role)
		}
		if !declared[string(r.Rule)] {
			t.Errorf("rule %s is listed but not declared", r.Rule)
		}
	}
	for r := range declared {
		if !listed[r] {
			t.Errorf("rule %s is missing from Rules()", r)
		}
	}
}

// #973: no fixer starts while the files its pull request changes are held
// by another claim or pull request; the start follows on the next run once
// they are free.
func TestFixerWaitsForHeldFiles(t *testing.T) {
	facts := func() Facts {
		f := base()
		f.ChangesRequested = []ChangeRequest{{PR: 9, ReviewID: "r1", Task: "#3"}}
		f.CIFailing = []CIFailure{{PR: 11, Head: "ccc", Task: "#5"}}
		f.Conflicts = []Conflict{{PR: 12, Head: "ddd", Task: "#6"}}
		return f
	}
	f := facts()
	f.FilesHeld = map[int]string{9: "PR #20", 11: "PR #20", 12: "builder-2 on #796"}
	got := Decide(f)
	if len(got.Starts) != 0 {
		t.Fatalf("started %+v while the files are held", got.Starts)
	}
	for _, want := range []string{"Waiting for PR #20: it holds files #9 changes", "Waiting for PR #20: it holds files #11 changes", "Waiting for builder-2 on #796: it holds files #12 changes"} {
		if !heldHas(got, want) {
			t.Errorf("no hold containing %q in %+v", want, got.Held)
		}
	}
	// Once they are free, the next run starts a builder with no manual retry.
	if got := Decide(facts()); len(got.Starts) != 3 || got.Starts[0].Role != RoleBuilder {
		t.Fatalf("after the hold clears: %+v", got.Starts)
	}
}

func TestFixerWaitsWhenHeldFilesCantBeRead(t *testing.T) {
	f := base()
	f.CIFailing = []CIFailure{{PR: 11, Head: "ccc", Task: "#5"}}
	f.FilesUnread = map[int]bool{11: true}
	got := Decide(f)
	if len(got.Starts) != 0 || !heldHas(got, "Couldn't read which files are held, so no builder is started for #11") {
		t.Fatalf("got %+v", got)
	}
	// Only the pull request whose read failed waits: another one's fixer
	// still starts (#1117).
	f.ChangesRequested = []ChangeRequest{{PR: 9, ReviewID: "r1", Task: "#3"}}
	got = Decide(f)
	if len(got.Starts) != 1 || got.Starts[0].PR != 9 || !heldHas(got, "no builder is started for #11") {
		t.Fatalf("one unread pull request: got %+v", got)
	}
}

func heldHas(d Decision, sub string) bool {
	for _, h := range d.Held {
		if strings.Contains(h.Why, sub) {
			return true
		}
	}
	return false
}

// #1110: no builder is started to merge a head can_merge holds for asked
// changes (PRHead.ChangesAsked, or a change request on it from an account
// with write access); without them, or for another pull request, it is.
func TestMergerSkipsChangesAsked(t *testing.T) {
	for _, c := range []struct {
		name    string
		ready   PRHead
		changes []ChangeRequest
		merges  bool
	}{
		{"nothing asked", PRHead{PR: 8, Head: "bbb"}, nil, true},
		{"changes asked on the head", PRHead{PR: 8, Head: "bbb", ChangesAsked: true}, nil, false},
		{"a writer's change request", PRHead{PR: 8, Head: "bbb"}, []ChangeRequest{{PR: 8, ReviewID: "r1", Task: "#3", Writer: true, TaskHeld: true}}, false},
		{"no write access", PRHead{PR: 8, Head: "bbb"}, []ChangeRequest{{PR: 8, ReviewID: "r1", Task: "#3", TaskHeld: true}}, true},
		{"another pull request's", PRHead{PR: 8, Head: "bbb"}, []ChangeRequest{{PR: 9, ReviewID: "r1", Task: "#3", Writer: true, TaskHeld: true}}, true},
	} {
		f := base()
		f.ReadyToMerge = []PRHead{c.ready}
		f.ChangesRequested = c.changes
		merged := false
		for _, s := range Decide(f).Starts {
			merged = merged || s.Rule == RuleMerge
		}
		if merged != c.merges {
			t.Errorf("%s: merge start %v, want %v", c.name, merged, c.merges)
		}
	}
}

// #1135: a pull request whose head changes no files gets no CI fixer and no
// changes builder, and the hold says so once; another pull request's fixer
// still starts. Without the count (not listed), builders start as before.
func TestNoBuilderForPullRequestThatChangesNoFiles(t *testing.T) {
	t.Parallel()
	f := base()
	f.CIFailing = []CIFailure{{PR: 11, Head: "ccc", Task: "#5"}}
	f.ChangesRequested = []ChangeRequest{{PR: 9, ReviewID: "r1", Task: "#3"}}
	if got := Decide(f); len(got.Starts) != 2 {
		t.Fatalf("count unknown: started %+v, want both fixers", got.Starts)
	}
	f.NoChanges = map[int]bool{11: true, 9: true}
	got := Decide(f)
	if len(got.Starts) != 0 {
		t.Fatalf("started %+v for pull requests that change no files", got.Starts)
	}
	for _, pr := range []int{9, 11} {
		n := 0
		for _, h := range got.Held {
			if h.Reason == HeldNoChanges && h.PR == pr && h.Why == NoChangesWhy(pr) {
				n++
			}
		}
		if n != 1 {
			t.Errorf("#%d: %d no_changes holds in %+v, want 1", pr, n, got.Held)
		}
	}
	if NoChangesWhy(11) != "#11 changes no files: its work is already on main." {
		t.Errorf("sentence %q", NoChangesWhy(11))
	}
	// Only the empty one is held: another pull request's fixer starts.
	f.NoChanges = map[int]bool{11: true}
	if got := Decide(f); len(got.Starts) != 1 || got.Starts[0].PR != 9 {
		t.Fatalf("one empty pull request: got %+v", got.Starts)
	}
}
