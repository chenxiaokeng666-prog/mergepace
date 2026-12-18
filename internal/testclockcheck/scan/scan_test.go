package scan

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

func TestFuncName(t *testing.T) {
	t.Parallel()
	f, err := parser.ParseFile(token.NewFileSet(), "p.go", "package p\nfunc A() {}\nfunc (s *S[T]) B() {}\n", 0)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range f.Decls {
		got = append(got, FuncName(d.(*ast.FuncDecl)))
	}
	if len(got) != 2 || got[0] != "A" || got[1] != "S.B" {
		t.Fatalf("names = %v", got)
	}
}

func TestFileMatches(t *testing.T) {
	t.Parallel()
	if !FileMatches("a/*_x.go", "a/b_x.go") || FileMatches("a/*_x.go", "a/b_y.go") {
		t.Fatal("pattern match is wrong")
	}
}
