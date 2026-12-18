package agentrules

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/principles"
)

func ruleP(title, whenFails string, c principles.Check) Block {
	return Block{Title: title, Text: title + " text", Principle: Principle{CheckedBy: ByRule, Check: &c, WhenFails: whenFails}}
}

func reviewerP(title, whenFails string) Block {
	return Block{Title: title, Text: title + " text", Principle: Principle{CheckedBy: ByReviewer, WhenFails: whenFails}}
}

func ids(blocks []Block) []string {
	var out []string
	for _, b := range blocks {
		out = append(out, b.ID)
	}
	return out
}

// Principles are numbered once: an edit keeps its id, a new one gets the
// next number, a deleted id is never handed out again (even when a save
// sends it back), duplicates get a new one, and plain blocks get none.
func TestNumberNeverReuses(t *testing.T) {
	t.Parallel()
	small := principles.Check{Kind: principles.MaxLines, Max: 400}
	first, next := Number(nil, 0, []Block{ruleP("A", Warn, small), {Title: "Plain", Text: "x", Principle: Principle{ID: "p9"}}, reviewerP("B", Warn)})
	if want := []string{"p1", "", "p2"}; !reflect.DeepEqual(ids(first), want) || next != 3 {
		t.Fatalf("first save: %v next %d", ids(first), next)
	}
	// Delete p2 (the highest), add one: it gets p3, not p2.
	second, next := Number(first, next, []Block{first[0], reviewerP("C", Warn)})
	if want := []string{"p1", "p3"}; !reflect.DeepEqual(ids(second), want) || next != 4 {
		t.Fatalf("after a delete: %v next %d", ids(second), next)
	}
	// A save that sends the deleted id back, or one id twice, gets new ones.
	back := reviewerP("B again", Warn)
	back.ID = "p2"
	twice := second[1]
	third, next := Number(second, next, []Block{second[0], back, second[1], twice})
	if want := []string{"p1", "p4", "p3", "p5"}; !reflect.DeepEqual(ids(third), want) || next != 6 {
		t.Fatalf("reused ids: %v next %d", ids(third), next)
	}
	// A made-up large id doesn't skip ahead.
	big := reviewerP("Big", Warn)
	big.ID = "p900"
	if got, n := Number(second, 4, []Block{big}); got[0].ID != "p4" || n != 5 {
		t.Fatalf("made-up id: %v next %d", ids(got), n)
	}
	// Numbering again is the same (a save numbered twice changes nothing).
	if again, n := Number(second, 4, third); !reflect.DeepEqual(ids(again), ids(third)) || n != next {
		t.Fatalf("numbering again: %v next %d", ids(again), n)
	}
	// Everything deleted: the next number is kept, so p1 isn't reused.
	none, next := Number(third, next, []Block{})
	if len(none) != 0 || next != 6 {
		t.Fatalf("all deleted: next %d", next)
	}
	if again, _ := Number(none, next, []Block{reviewerP("D", Warn)}); again[0].ID != "p6" {
		t.Fatalf("after all were deleted: %v", ids(again))
	}
	// No principles at all: the next number isn't touched.
	if _, n := Number([]Block{{Title: "T", Text: "x"}}, 0, []Block{{Title: "T", Text: "x"}}); n != 0 {
		t.Fatalf("no principles: next %d", n)
	}
}

// Old blocks (no principle fields) read unchanged: through JSON, as plain
// advice, and with the same rules version as before principles.
func TestOldBlocksReadUnchanged(t *testing.T) {
	t.Parallel()
	var blocks []Block
	if err := json.Unmarshal([]byte(`[{"title":"T","text":"x","roles":["builder"]}]`), &blocks); err != nil {
		t.Fatal(err)
	}
	if want := []Block{{Title: "T", Text: "x", Roles: []string{"builder"}}}; !reflect.DeepEqual(Clean(blocks), want) {
		t.Fatalf("read: %+v", blocks)
	}
	if blocks[0].IsPrinciple() || blocks[0].Fails() != Advise || blocks[0].RuleChecked() || blocks[0].ReviewerChecked() {
		t.Fatalf("an old block must read as advice: %+v", blocks[0])
	}
	b, _ := json.Marshal(Stack(Server(Starter())))
	if strings.Contains(string(b), `"id":`) || strings.Contains(string(b), `"when_fails":`) || strings.Contains(string(b), `"stricter_from":`) {
		t.Fatalf("plain rules gained fields: %s", b)
	}
	// The rules version is what it was before principles (the same
	// approvals keep recording the same rules).
	if v := Version(Stack(Server(Starter()), Repository("acme/app", []Block{{Title: "T", Text: "x", Roles: []string{"builder"}}})), nil); v != "4978bd6e3f17cab8" {
		t.Fatalf("version: %q, was 4978bd6e3f17cab8 before principles", v)
	}
	if Server(Starter()).From.Label != StarterLabel {
		t.Fatal("the starter rules aren't the starter rules any more")
	}
}

// An unknown "when it fails" reads as Send back, the strictest; a
// principle that doesn't say reads as Warn; an unknown checked_by counts
// as both.
func TestWhenFailsReadsFailClosed(t *testing.T) {
	t.Parallel()
	p := Principle{CheckedBy: ByReviewer, WhenFails: "explode"}
	if p.Fails() != SendBack {
		t.Fatalf("unknown when it fails = %q, want send_back", p.Fails())
	}
	if (Principle{CheckedBy: ByReviewer}).Fails() != Warn {
		t.Fatal("a principle that doesn't say must read as Warn")
	}
	if Strictness("explode") != Strictness(SendBack) || Stricter(Warn, "explode") != SendBack {
		t.Fatal("unknown must be the strictest")
	}
	odd := Principle{CheckedBy: "someone"}
	if !odd.RuleChecked() || !odd.ReviewerChecked() {
		t.Fatal("an unknown checked_by must count as both")
	}
	// Order, strictest first.
	for i := 1; i < len(WhenFailsOrder); i++ {
		if Strictness(WhenFailsOrder[i-1]) <= Strictness(WhenFailsOrder[i]) {
			t.Fatalf("order: %v", WhenFailsOrder)
		}
	}
	// Clean starts a hand-written principle at Warn and reads names.
	got := Clean([]Block{{Title: "T", Text: "x", Principle: Principle{CheckedBy: " Reviewer ", ID: " P1 "}}, {Title: "U", Text: "y", Principle: Principle{CheckedBy: "reviewer", WhenFails: "Block merge"}}})
	if got[0].WhenFails != Warn || got[0].CheckedBy != ByReviewer || got[0].ID != "p1" || got[1].WhenFails != BlockMerge {
		t.Fatalf("cleaned: %+v", got)
	}
}

// Check refuses principles it can't use, in plain words.
func TestCheckPrinciples(t *testing.T) {
	t.Parallel()
	good := []Block{
		ruleP("Small", Warn, principles.Check{Kind: principles.MaxLines, Max: 400}),
		reviewerP("Clean", BlockMerge),
		{Title: "Both", Text: "x", Principle: Principle{CheckedBy: ByBoth, Check: &principles.Check{Kind: principles.AddsPattern, Pattern: "net/http"}, ExceptIn: []string{"internal/integration/**"}, ID: "p4"}},
	}
	if err := Check("acme/app", good); err != nil {
		t.Fatal(err)
	}
	dup := Clean(good)
	dup[0].ID, dup[1].ID = "p1", "p1"
	for name, c := range map[string]struct {
		blocks []Block
		msg    string
	}{
		"no checked_by":       {[]Block{{Title: "T", Text: "x", Principle: Principle{WhenFails: Warn}}}, "not how it's checked"},
		"bad checked_by":      {[]Block{{Title: "T", Text: "x", Principle: Principle{CheckedBy: "ai"}}}, "use reviewer, rule or both"},
		"bad when_fails":      {[]Block{{Title: "T", Text: "x", Principle: Principle{CheckedBy: ByReviewer, WhenFails: "explode"}}}, "advise, warn, block_merge or send_back"},
		"rule without check":  {[]Block{{Title: "T", Text: "x", Principle: Principle{CheckedBy: ByRule}}}, "has none"},
		"reviewer with check": {[]Block{{Title: "T", Text: "x", Principle: Principle{CheckedBy: ByReviewer, Check: &principles.Check{Kind: principles.OutsidePaths}}}}, "reviewer only"},
		"bad check":           {[]Block{ruleP("T", Warn, principles.Check{Kind: principles.MaxLines})}, "number from 1"},
		"applies inside":      {[]Block{ruleP("T", Warn, principles.Check{Kind: principles.OutsidePaths, AppliesTo: []string{"a/**"}})}, "on the principle itself"},
		"bad applies to":      {[]Block{{Title: "T", Text: "x", Principle: Principle{CheckedBy: ByReviewer, AppliesTo: []string{"/abs"}}}}, "without a leading /"},
		"bad id":              {[]Block{{Title: "T", Text: "x", Principle: Principle{CheckedBy: ByReviewer, ID: "x1"}}}, "p and a number"},
		"same id twice":       {dup, "has the id p1, which another principle"},
	} {
		if err := Check("acme/app", c.blocks); err == nil || !strings.Contains(err.Error(), c.msg) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Principles in the stack carry their full id and when they fail; an
// override from below can only tighten, never loosen, and only for a
// principle from a level above it.
func TestStackOverridesOnlyTighten(t *testing.T) {
	t.Parallel()
	server := Server(Clean([]Block{{Title: "Plain", Text: "x"}, func() Block { b := reviewerP("Tests", BlockMerge); b.ID = "p1"; return b }(), func() Block { b := reviewerP("Docs", Warn); b.ID = "p2"; return b }()}))
	repoBlock := reviewerP("Own", Warn)
	repoBlock.ID = "p1"
	repo := Repository("acme/app", Clean([]Block{repoBlock}))
	repo.Overrides = []Override{
		{Principle: "server:p1", WhenFails: Warn},     // looser: ignored
		{Principle: "server:p2", WhenFails: SendBack}, // stricter: applies
		{Principle: "repo:p1", WhenFails: SendBack},   // its own level: ignored
		{Principle: "server:p9", WhenFails: SendBack}, // no such principle
	}
	got := Stack(server, repo)
	if got[0].ID != "" || got[0].WhenFails != "" {
		t.Fatalf("plain block: %+v", got[0])
	}
	if got[1].ID != "server:p1" || got[1].WhenFails != BlockMerge || got[1].StricterFrom != nil {
		t.Fatalf("a looser override changed it: %+v", got[1])
	}
	if got[2].ID != "server:p2" || got[2].WhenFails != SendBack || got[2].StricterFrom == nil || got[2].StricterFrom.Level != LevelRepository {
		t.Fatalf("a stricter override didn't apply: %+v", got[2])
	}
	if got[3].ID != "repo:p1" || got[3].WhenFails != Warn {
		t.Fatalf("an override of its own level applied: %+v", got[3])
	}
	// An unknown override value tightens to Send back (fail closed).
	repo.Overrides = []Override{{Principle: "server:p2", WhenFails: "explode"}}
	if got := Stack(server, repo); got[2].WhenFails != SendBack {
		t.Fatalf("unknown override: %+v", got[2])
	}
}

// Overrides are refused unless they name a principle above, once, with a
// value stricter than Advise.
func TestCheckOverrides(t *testing.T) {
	t.Parallel()
	if err := CheckOverrides("acme/app", LevelRepository, CleanOverrides([]Override{{Principle: " Server:p1 ", WhenFails: "Send back"}, {Principle: "org:p2", WhenFails: Warn}})); err != nil {
		t.Fatal(err)
	}
	many := make([]Override, MaxOverrides+1)
	for name, c := range map[string]struct {
		o   []Override
		msg string
	}{
		"not an id":    {[]Override{{Principle: "p1", WhenFails: Warn}}, "isn't a principle id"},
		"own level":    {[]Override{{Principle: "repo:p1", WhenFails: Warn}}, "isn't from a level above"},
		"twice":        {[]Override{{Principle: "server:p1", WhenFails: Warn}, {Principle: "server:p1", WhenFails: SendBack}}, "two stricter overrides"},
		"unknown":      {[]Override{{Principle: "server:p1", WhenFails: "explode"}}, "needs when it fails"},
		"advise":       {[]Override{{Principle: "server:p1", WhenFails: Advise}}, "never stricter"},
		"too many":     {many, "the most is 50"},
		"leading zero": {[]Override{{Principle: "server:p01", WhenFails: Warn}}, "isn't a principle id"},
	} {
		if err := CheckOverrides("acme/app", LevelRepository, c.o); err == nil || !strings.Contains(err.Error(), c.msg) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := CheckOverrides("this server", LevelServer, []Override{{Principle: "server:p1", WhenFails: Warn}}); err == nil {
		t.Error("the server has no level above")
	}
}

// RuleCheck carries the principle's applies to and except in.
func TestRuleCheck(t *testing.T) {
	t.Parallel()
	p := Principle{CheckedBy: ByRule, Check: &principles.Check{Kind: principles.AddsPattern, Pattern: "net/http"}, ExceptIn: []string{"internal/integration/**"}}
	c, ok := p.RuleCheck()
	if !ok || !reflect.DeepEqual(c.ExceptIn, p.ExceptIn) || c.Pattern != "net/http" {
		t.Fatalf("RuleCheck: %+v %v", c, ok)
	}
	if _, ok := (Principle{CheckedBy: ByReviewer}).RuleCheck(); ok {
		t.Fatal("a reviewer principle has no rule check")
	}
}
