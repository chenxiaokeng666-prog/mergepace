// Package scan holds the small source-scanning helpers the clock guards
// share (internal/clockcheck and internal/testclockcheck): the name of a
// method's receiver, allow-list file patterns and a walk over Go files.
package scan

import (
	"go/ast"
	"io/fs"
	"path"
	"path/filepath"
	"strings"
)

// RecvName is the type name of a method receiver, without * or type
// parameters.
func RecvName(e ast.Expr) string {
	switch t := e.(type) {
	case *ast.StarExpr:
		return RecvName(t.X)
	case *ast.IndexExpr:
		return RecvName(t.X)
	case *ast.IndexListExpr:
		return RecvName(t.X)
	case *ast.Ident:
		return t.Name
	}
	return "?"
}

// FuncName is a declaration's name as the allow-lists write it: "Name", or
// "Type.Name" for a method.
func FuncName(fd *ast.FuncDecl) string {
	fn := fd.Name.Name
	if fd.Recv != nil && len(fd.Recv.List) > 0 {
		fn = RecvName(fd.Recv.List[0].Type) + "." + fn
	}
	return fn
}

// FileMatches says whether an allow-list entry's Dir (a package directory, or a
// path.Match pattern such as internal/route/*) names the directory or file.
func FileMatches(pattern, file string) bool {
	ok, err := path.Match(pattern, file)
	return err == nil && ok
}

// WalkGo calls fn for every .go file under dir (a directory on disk) that
// keep accepts, with its path and its slash-separated path from root. It
// skips .git, vendor and testdata directories.
func WalkGo(root, dir string, keep func(name string) bool, fn func(path, rel string) error) error {
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "vendor", "testdata", "node_modules":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || !keep(p) {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		return fn(p, filepath.ToSlash(rel))
	})
}
