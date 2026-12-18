package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// storePartsSkipped lists the interfaces internal/web may look for on
// Launch.Store that launcherDB leaves out on purpose, each with its reason.
// Keep it short: a part left out turns a feature off silently (#2970).
var storePartsSkipped = map[string]string{}

// webStoreParts reads internal/web's source and returns, for each interface
// type-asserted on Launch.Store, the methods it needs (embedded interfaces
// of the same package included) and the file that asserts it.
func webStoreParts(t *testing.T) (methods map[string][]string, where map[string]string) {
	t.Helper()
	files, err := filepath.Glob("../../internal/web/*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("can't list internal/web: %v", err)
	}
	fset := token.NewFileSet()
	ifaces := map[string]*ast.InterfaceType{}
	where = map[string]string{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", f, err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.TypeSpec:
				if it, ok := n.Type.(*ast.InterfaceType); ok {
					ifaces[n.Name.Name] = it
				}
			case *ast.TypeAssertExpr:
				sel, ok := n.X.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "Store" {
					return true
				}
				inner, ok := sel.X.(*ast.SelectorExpr)
				if !ok || inner.Sel.Name != "Launch" {
					return true
				}
				if id, ok := n.Type.(*ast.Ident); ok {
					if _, seen := where[id.Name]; !seen {
						where[id.Name] = filepath.Base(f)
					}
				} else {
					t.Errorf("%s asserts a Launch.Store part this test can't read: name the interface", filepath.Base(f))
				}
			}
			return true
		})
	}
	if len(where) == 0 {
		t.Fatal("found no Launch.Store assertions in internal/web: the test no longer reads them")
	}
	var collect func(name string, depth int) []string
	collect = func(name string, depth int) []string {
		it, ok := ifaces[name]
		if !ok || depth > 10 {
			t.Errorf("interface %s (asserted on Launch.Store) isn't declared in internal/web: this test can't check it", name)
			return nil
		}
		var out []string
		for _, m := range it.Methods.List {
			if len(m.Names) > 0 {
				out = append(out, m.Names[0].Name)
				continue
			}
			if id, ok := m.Type.(*ast.Ident); ok {
				out = append(out, collect(id.Name, depth+1)...)
			} else {
				t.Errorf("interface %s embeds a type this test can't read", name)
			}
		}
		return out
	}
	methods = map[string][]string{}
	for name := range where {
		methods[name] = collect(name, 0)
	}
	return methods, where
}

// #2973: internal/web finds optional parts on Launch.Store by type
// assertion, so a method launcherDB lacks turns a feature off with every
// test still green. Every part it looks for must be on launcherDB.
func TestLauncherDBHasEveryStorePartWebLooksFor(t *testing.T) {
	t.Parallel()
	methods, where := webStoreParts(t)
	typ := reflect.TypeOf(launcherDB{})
	var names []string
	for n := range methods {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		if _, ok := storePartsSkipped[name]; ok {
			continue
		}
		var missing []string
		for _, m := range methods[name] {
			if _, ok := typ.MethodByName(m); !ok {
				missing = append(missing, m)
			}
		}
		if len(missing) > 0 {
			t.Errorf("launcherDB doesn't implement web.%s (asserted on Launch.Store in internal/web/%s): missing %s. Add the methods to launcherDB in cmd/mergepace/persist.go, or list the interface in storePartsSkipped with the reason.",
				name, where[name], strings.Join(missing, ", "))
		}
	}
	for name := range storePartsSkipped {
		if _, ok := methods[name]; !ok {
			t.Errorf("storePartsSkipped lists %s, which internal/web no longer asserts on Launch.Store: remove it", name)
		}
	}
}
