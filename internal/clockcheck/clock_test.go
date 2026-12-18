package clockcheck

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/testclockcheck/scan"
)

// guarded are the packages whose non-test code must read the clock it is
// given, so a test's fake clock reaches every call (#5481). Paths are from
// the repository root.
var guarded = []string{
	"internal/web",
	"internal/store",
	"internal/route",
	"internal/dispatch",
	"cmd/mergepace",
}

// call is one direct time.Now() call: its file (slash-separated, from the
// repository root) and its enclosing function ("Server.Name" for a method,
// "Name" for a function, "(package level)" outside any function).
type call struct{ File, Func string }

// scanSource returns the direct time.Now() calls in src, a Go source file
// called name. It follows the file's own names for the time package (an
// import alias), and ignores time.Now used as a value, time.Since and the
// like.
func scanSource(name string, src string) ([]call, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, 0)
	if err != nil {
		return nil, err
	}
	names := map[string]bool{}
	for _, im := range f.Imports {
		if im.Path.Value != `"time"` {
			continue
		}
		n := "time"
		if im.Name != nil {
			n = im.Name.Name
		}
		if n != "_" && n != "." {
			names[n] = true
		}
	}
	if len(names) == 0 {
		return nil, nil
	}
	var out []call
	visit := func(fn string, root ast.Node) {
		ast.Inspect(root, func(n ast.Node) bool {
			c, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := c.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Now" {
				return true
			}
			if id, ok := sel.X.(*ast.Ident); ok && names[id.Name] && id.Obj == nil {
				out = append(out, call{File: name, Func: fn})
			}
			return true
		})
	}
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok {
			visit("(package level)", d)
			continue
		}
		visit(scan.FuncName(fd), fd)
	}
	return out, nil
}

// check compares the calls found with the allow-list: it returns one line
// for each call not allowed and one for each entry that matches no call or
// has no reason.
func check(found []call, allow []Entry) []string {
	var bad []string
	used := make([]bool, len(allow))
	for _, e := range allow {
		if strings.TrimSpace(e.Reason) == "" {
			bad = append(bad, fmt.Sprintf("allow-list entry %s %s has no reason: say why the real clock is right here", e.File, e.Func))
		}
	}
	for _, c := range found {
		ok := false
		for i, e := range allow {
			if e.Func == c.Func && scan.FileMatches(e.File, c.File) {
				used[i] = true
				ok = true
			}
		}
		if !ok {
			bad = append(bad, fmt.Sprintf("%s, in %s: direct time.Now(). Use the server's clock (s.Now(), the Router clock, the dispatcher's clock), or add a line with a reason to the allow-list in internal/clockcheck/allow.go", c.File, c.Func))
		}
	}
	for i, e := range allow {
		if !used[i] {
			bad = append(bad, fmt.Sprintf("allow-list entry %s %s matches no time.Now() call any more: remove it from internal/clockcheck/allow.go", e.File, e.Func))
		}
	}
	sort.Strings(bad)
	return bad
}

func TestScanSource(t *testing.T) {
	t.Parallel()
	const src = `package p

import (
	"time"
	clk "time"
)

type S struct{}

var started = time.Now()

func (s *S) Method() { _ = time.Now() }

func Plain() {
	_ = clk.Now()
	_ = time.Since(time.Time{})
	f := time.Now // a value, not a call
	_ = f
	time := fake{}
	_ = time.Now()
}

type fake struct{}

func (fake) Now() int { return 0 }
`
	got, err := scanSource("p/p.go", src)
	if err != nil {
		t.Fatal(err)
	}
	want := []call{{"p/p.go", "(package level)"}, {"p/p.go", "S.Method"}, {"p/p.go", "Plain"}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
}

func TestCheck(t *testing.T) {
	t.Parallel()
	found := []call{{"a.go", "F"}, {"a.go", "G"}}
	if bad := check(found, []Entry{{"a.go", "F", "x"}, {"a.go", "G", "y"}}); len(bad) != 0 {
		t.Fatalf("all allowed: %v", bad)
	}
	bad := check(found, []Entry{{"a.go", "F", "x"}})
	if len(bad) != 1 || !strings.Contains(bad[0], "a.go, in G") || !strings.Contains(bad[0], "s.Now()") {
		t.Fatalf("new call: %v", bad)
	}
	bad = check(found, []Entry{{"a.go", "F", "x"}, {"a.go", "G", "y"}, {"a.go", "H", "z"}})
	if len(bad) != 1 || !strings.Contains(bad[0], "a.go H matches no time.Now() call") {
		t.Fatalf("stale entry: %v", bad)
	}
	bad = check(found, []Entry{{"a.go", "F", " "}, {"a.go", "G", "y"}})
	if len(bad) != 1 || !strings.Contains(bad[0], "has no reason") {
		t.Fatalf("no reason: %v", bad)
	}
}

// TestNoNewDirectNow fails on a direct time.Now() in non-test code of the
// guarded packages that isn't on the allow-list.
func TestNoNewDirectNow(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..")
	var found []call
	for _, dir := range guarded {
		notTest := func(p string) bool { return !strings.HasSuffix(p, "_test.go") }
		err := scan.WalkGo(root, filepath.Join(root, filepath.FromSlash(dir)), notTest, func(p, rel string) error {
			src, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			cs, err := scanSource(rel, string(src))
			found = append(found, cs...)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(found) == 0 {
		t.Fatal("found no time.Now() call at all: the scan is looking in the wrong place")
	}
	for _, line := range check(found, Allowed) {
		t.Error(line)
	}
}

func TestAllowEntryMayBeAPattern(t *testing.T) {
	t.Parallel()
	found := []call{{File: "internal/route/x_issues.go", Func: "F"}}
	if bad := check(found, []Entry{{"internal/route/*_issues.go", "F", "why"}}); len(bad) != 0 {
		t.Fatalf("pattern entry should allow the call: %v", bad)
	}
	if bad := check(found, []Entry{{"internal/route/*_other.go", "F", "why"}}); len(bad) != 2 {
		t.Fatalf("a pattern that matches nothing should fail twice (call, stale entry): %v", bad)
	}
}
