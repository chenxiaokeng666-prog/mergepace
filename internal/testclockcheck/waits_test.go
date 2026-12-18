package testclockcheck

import (
	"go/ast"
	"strings"
)

// The names that hold a time limit. A short duration assigned to a field or
// variable with one of these endings is a real wait in disguise (#6507).
var limitSuffixes = []string{"wait", "timeout", "limit", "deadline", "every"}

func limitName(name string) bool {
	lower := strings.ToLower(name)
	for _, s := range limitSuffixes {
		if strings.HasSuffix(lower, s) {
			return true
		}
	}
	return false
}

// hasTimeUnit says whether the expression names a time unit (time.Second):
// a bare number such as Limit: 3 is not a duration.
func hasTimeUnit(e ast.Expr, names map[string]bool) bool {
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if id, ok := sel.X.(*ast.Ident); ok && names[id.Name] {
				if _, unit := unitNS[sel.Sel.Name]; unit {
					found = true
				}
			}
		}
		return !found
	})
	return found
}

// shortDuration says whether e is a constant duration above zero and under
// the timeout bound. Zero means "no limit" and a call such as pageWait(x) is
// not a constant, so neither counts.
func shortDuration(e ast.Expr, names map[string]bool) bool {
	if !hasTimeUnit(e, names) {
		return false
	}
	d, ok := constDuration(e, names)
	return ok && d > 0 && d < float64(timeoutBound)
}

// fieldName is the name an expression assigns to: x, or the field in a.x.
func fieldName(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return x.Sel.Name
	}
	return ""
}

var timerFuncs = []string{"After", "NewTimer", "Tick", "NewTicker"}

// waitFindings returns the real-time uses in root that the first guard
// missed: a short time limit set as a field or variable, and a real timer
// (time.After and the like). It looks at every function in a test file, so
// a helper counts like a test.
func waitFindings(root ast.Node, names map[string]bool, bubbles map[*ast.FuncLit]bool) []string {
	var out []string
	limit := func(name string, v ast.Expr) {
		if limitName(name) && shortDuration(v, names) {
			out = append(out, "sets "+name+" to a duration under "+timeoutBound.String()+" (a name ending in Wait, Timeout, Limit, Deadline or Every)")
		}
	}
	inspectOutside(root, bubbles, func(n ast.Node) {
		switch x := n.(type) {
		case *ast.AssignStmt:
			if len(x.Lhs) == len(x.Rhs) {
				for i := range x.Lhs {
					limit(fieldName(x.Lhs[i]), x.Rhs[i])
				}
			}
		case *ast.ValueSpec:
			if len(x.Names) == len(x.Values) {
				for i := range x.Names {
					limit(x.Names[i].Name, x.Values[i])
				}
			}
		case *ast.KeyValueExpr:
			if id, ok := x.Key.(*ast.Ident); ok {
				limit(id.Name, x.Value)
			}
		case *ast.CallExpr:
			for _, fn := range timerFuncs {
				if isTimeCall(x, names, fn) && len(x.Args) == 1 && shortDuration(x.Args[0], names) {
					out = append(out, "starts a real timer under "+timeoutBound.String()+" with time."+fn)
				}
			}
		}
	})
	return out
}
