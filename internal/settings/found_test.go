package settings

import (
	"slices"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost"
	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/match"
	"github.com/mergepace/mergepace/internal/mergerule"
)

func found(risky, generated []string) codehost.FoundNow {
	var f codehost.FoundNow
	for _, p := range risky {
		f.Lists.Risky = append(f.Lists.Risky, match.Entry{Pattern: p, From: "CODEOWNERS"})
	}
	for _, p := range generated {
		f.Lists.Generated = append(f.Lists.Generated, match.Entry{Pattern: p, From: ".gitattributes"})
	}
	f.Saved = true
	return f
}

func riskyLine(c config.Config) []string { return c.Merge.Rules[1].When.Touches }

func TestJoinFound(t *testing.T) {
	base := config.Default()
	keep := slices.Clone(riskyLine(base))
	keepGen := slices.Clone(base.Generated)
	f := found([]string{"ledger/**", "CODEOWNERS"}, []string{"api/gen/**"})
	file := mergerule.Facts{Files: []string{"ledger/books.go"}, CI: mergerule.Passing}

	got := JoinFound(base, f, nil)
	if d := got.Merge.Decide(file); d.Name != mergerule.LineRisky {
		t.Errorf("a found entry: decided %+v, want the Risky files line", d)
	}
	if !slices.Contains(got.Merge.RiskyPaths(), "ledger/**") || !slices.Contains(got.Generated, "api/gen/**") {
		t.Errorf("risky %v, generated %v", got.Merge.RiskyPaths(), got.Generated)
	}
	if !slices.Equal(riskyLine(base), keep) || !slices.Equal(base.Generated, keepGen) {
		t.Error("JoinFound changed the settings it was given")
	}

	// risky_found_off removes only the found entries it names, ignoring
	// case; never a pattern of the list in force.
	off := JoinFound(base, f, []string{"LEDGER/**", "**/migrations/**"})
	if off.Merge.Risky(file) || !slices.Contains(off.Merge.RiskyPaths(), "CODEOWNERS") || !slices.Contains(off.Merge.RiskyPaths(), "**/migrations/**") {
		t.Errorf("turned off: %v", off.Merge.RiskyPaths())
	}
	if !off.Merge.Risky(mergerule.Facts{Files: []string{"db/migrations/1.sql"}}) {
		t.Error("turning off a pattern of the list in force made it not risky")
	}
	// A list that can't be read turns nothing off.
	for _, bad := range [][]string{{"ledger/**", "two words"}, {"ledger/**", "x​"}, slices.Repeat([]string{"ledger/**"}, MaxRiskyFoundOff+1)} {
		if got := JoinFound(base, f, bad); !got.Merge.Risky(file) {
			t.Errorf("unreadable %q turned an entry off", bad[len(bad)-1])
		}
	}

	// Nothing found or saved yet: the lists in force alone.
	if got := JoinFound(base, codehost.FoundNow{CantRead: true}, nil); !slices.Equal(riskyLine(got), keep) || len(got.Merge.Found) != 0 {
		t.Errorf("nothing found: %v", got.Merge.RiskyPaths())
	}
	// Saved entries that can't be read: every file is risky.
	unknown := found(nil, nil)
	unknown.CantLoad = true
	got = JoinFound(base, unknown, []string{"**/*.go"})
	for _, p := range []string{"web/app.ts", "docs/a.md"} {
		if d := got.Merge.Decide(mergerule.Facts{Files: []string{p}, CI: mergerule.Passing}); d.Name != mergerule.LineRisky {
			t.Errorf("%s while found entries can't be read: %+v", p, d)
		}
	}

	// "Risky files" looser than "Anything else": found entries, and entries
	// that can't be read, never loosen a decision.
	loose := base
	loose.Merge = mergerule.Answers{AgentsMerge: mergerule.MergeNothing, Rest: mergerule.Outcome{Kind: mergerule.People, People: 3}, Risky: mergerule.Outcome{Kind: mergerule.ReviewerAgent}, RiskyFiles: []string{"**/migrations/**"}}.Lines()
	for _, fn := range []codehost.FoundNow{found([]string{"src/**"}, nil), unknown} {
		got := JoinFound(loose, fn, nil)
		d := got.Merge.Decide(mergerule.Facts{Files: []string{"src/app.go"}, CI: mergerule.Passing})
		if d.Outcome != (mergerule.Outcome{Kind: mergerule.People, People: 3}) {
			t.Errorf("CantLoad %v: decided %+v, want 3 people", fn.CantLoad, d)
		}
		if !got.Merge.Risky(mergerule.Facts{Files: []string{"src/app.go"}}) {
			t.Errorf("CantLoad %v: the risky-files list in force lacks src/app.go", fn.CantLoad)
		}
	}

	// Hand-written rules keep their lines; the risky-files list in force
	// still has the found entries.
	own := base
	own.Merge = mergerule.Policy{Rules: []mergerule.Rule{{Name: "Web", When: mergerule.Cond{Touches: []string{"web/**"}}, Then: mergerule.Outcome{Kind: mergerule.AgentMerges}}}, Default: mergerule.Outcome{Kind: mergerule.People, People: 1}}
	got = JoinFound(own, f, nil)
	if !slices.Equal(got.Merge.Rules[0].When.Touches, []string{"web/**"}) || !got.Merge.Risky(file) {
		t.Errorf("hand-written: %+v", got.Merge)
	}
}

func TestRiskyFoundOffValidate(t *testing.T) {
	ok := From("acme/app", config.Default())
	ok.RiskyFoundOff = []string{"db/migrate/**", "go.mod"}
	if err := ok.Validate(); err != nil {
		t.Fatalf("valid list: %v", err)
	}
	for _, tc := range []struct {
		list []string
		want string
	}{
		{[]string{"two words"}, "one file pattern"},
		{[]string{"a​b"}, "hidden characters"},
		{[]string{strings.Repeat("a", mergerule.MaxPattern+1)}, "at most"},
		{[]string{"go.mod", "GO.MOD"}, "twice"},
		{[]string{Unknown}, "never a found entry"},
		{slices.Repeat([]string{"x"}, MaxRiskyFoundOff+1), "At most"},
	} {
		st := ok
		st.RiskyFoundOff = tc.list
		if err := st.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%.30q: %v, want %q", tc.list, err, tc.want)
		}
	}
	st := ok
	st.RiskyFoundOff = []string{" go.mod ", ""}
	if got := st.Clean().RiskyFoundOff; !slices.Equal(got, []string{"go.mod"}) {
		t.Errorf("Clean: %q", got)
	}
}
