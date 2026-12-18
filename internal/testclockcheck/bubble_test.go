package testclockcheck

import (
	"go/ast"
	"strconv"
	"testing"
)

// bubbleBodies returns the function literals the file runs inside a
// testing/synctest bubble: the second argument of each synctest.Test call.
// Inside one, time.Sleep, timers and context timeouts use the bubble's fake
// clock, which moves only when every goroutine in it is blocked, so they
// are not real waits (#6553). A function passed by name is not counted: the
// guard can't see that it only ever runs in a bubble.
func bubbleBodies(f *ast.File) map[*ast.FuncLit]bool {
	pkg := map[string]bool{}
	for _, im := range f.Imports {
		if p, err := strconv.Unquote(im.Path.Value); err != nil || p != "testing/synctest" {
			continue
		}
		n := "synctest"
		if im.Name != nil {
			n = im.Name.Name
		}
		if n != "_" && n != "." {
			pkg[n] = true
		}
	}
	out := map[*ast.FuncLit]bool{}
	if len(pkg) == 0 {
		return out
	}
	ast.Inspect(f, func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok || len(c.Args) != 2 {
			return true
		}
		sel, ok := c.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Test" {
			return true
		}
		if id, ok := sel.X.(*ast.Ident); !ok || !pkg[id.Name] || id.Obj != nil {
			return true
		}
		if lit, ok := c.Args[1].(*ast.FuncLit); ok {
			out[lit] = true
		}
		return true
	})
	return out
}

// inspectOutside calls fn for every node under root except those inside a
// synctest bubble's body.
func inspectOutside(root ast.Node, bubbles map[*ast.FuncLit]bool, fn func(ast.Node)) {
	ast.Inspect(root, func(n ast.Node) bool {
		if lit, ok := n.(*ast.FuncLit); ok && bubbles[lit] {
			return false
		}
		if n != nil {
			fn(n)
		}
		return true
	})
}

// TestBubbleIsTheWayOut writes each real-time call fresh, once outside a
// synctest bubble and once inside: outside fails the guard, inside passes
// (#6553).
func TestBubbleIsTheWayOut(t *testing.T) {
	t.Parallel()
	calls := map[string]string{
		"Sleep":        "time.Sleep(10 * time.Millisecond)",
		"After":        "<-time.After(time.Second)",
		"NewTimer":     "time.NewTimer(time.Second)",
		"NewTicker":    "time.NewTicker(time.Second)",
		"Tick":         "time.Tick(time.Second)",
		"WithTimeout":  "context.WithTimeout(ctx, 2*time.Second)",
		"WithDeadline": "context.WithDeadline(ctx, time.Now().Add(time.Second))",
		"LimitField":   "app.rulesWait = 50 * time.Millisecond",
		"Elapsed":      "start := time.Now(); if time.Since(start) > time.Second { t.Fatal() }",
	}
	for name, call := range calls {
		for _, c := range []struct {
			imp, body string
			want      int
		}{
			{"", call, 1},
			{`"testing/synctest"`, "synctest.Test(t, func(t *testing.T) {\n\t\t" + call + "\n\t})", 0},
			{`st "testing/synctest"`, "st.Test(t, func(t *testing.T) {\n\t\t" + call + "\n\t})", 0},
			// Not the synctest package: still real time.
			{"", "other.Test(t, func(t *testing.T) {\n\t\t" + call + "\n\t})", 1},
			{`"testing/synctest"`, "synctest.Test(t, run)\n\t" + call, 1},
		} {
			src := "package p\n\nimport (\n\t\"context\"\n\t\"testing\"\n\t\"time\"\n\t" + c.imp + "\n)\n\nfunc TestX(t *testing.T) {\n\t" + c.body + "\n}\n"
			got, err := scanSource("p/p_test.go", src)
			if err != nil {
				t.Fatalf("%s: %v\n%s", name, err, src)
			}
			if len(got) != c.want {
				t.Errorf("%s: %d findings, want %d\n%s\n%v", name, len(got), c.want, src, got)
			}
		}
	}
}
