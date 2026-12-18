// Package testclockcheck keeps new tests off the real clock. Its test fails
// on test code that depends on real time (it flakes under -race on a busy
// runner, #6035): an elapsed-time assertion, a real sleep, a short
// context timeout, a short time limit set on a field or variable (a name ending
// in Wait, Timeout, Limit, Deadline or Every), a real timer, a package-level
// variable swapped without t.Cleanup (or in a parallel test), or a name ending
// in Fast or Quickly. The same calls inside a testing/synctest bubble
// (synctest.Test) run on fake time and pass (docs/dev/testing-time.md). The
// only other way to opt out is a line on Allowed, with a reason.
package testclockcheck

import (
	"embed"
	"io/fs"
	"path"
	"strings"
)

// Entry allows the real-time use of one test function, wherever it sits in
// its package: moving a test to another file needs no change here.
type Entry struct {
	Dir    string // the package directory from the repository root, with slashes; may be a path.Match pattern
	Func   string // "Name", or "Type.Name" for a method; "(package level)" outside a function
	Reason string // why real time is needed here, or the issue that removes it
	File   string // the allow file the line is in (internal/testclockcheck/allow/...), for messages; empty for an entry made in a test
}

// where names the entry's line for a message: its allow file, or the
// directory of allow files when it has none.
func (e Entry) where() string {
	if e.File == "" {
		return allowDir
	}
	return e.File
}

// allowDir is where the allow files live, from the repository root.
const allowDir = "internal/testclockcheck/allow"

//go:embed allow
var allowFS embed.FS

// Allowed are the existing tests that use real time, one per line of the
// allow files (package directory, function and reason, split by tabs). There
// is one file per test file, allow/<package dir>/<test file>.txt (a test
// that can't be found is in allow/<package dir>/unmapped.txt), so a task that
// fixes tests edits only its own files. The lists are text files because they
// name every package, including the code host's, and Go files outside an
// adapter may not name a vendor. A line that has a task says which; that task
// removes its entry. A line is removed when its test no longer matches. The
// lists may not grow past maxAllowed in total (max.go).
var Allowed = loadAllowed(allowFS)

func loadAllowed(fsys fs.FS) []Entry {
	var out []Entry
	err := fs.WalkDir(fsys, "allow", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".txt") {
			return err
		}
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		for _, e := range parseAllowed(string(b)) {
			e.File = path.Join("internal/testclockcheck", p)
			out = append(out, e)
		}
		return nil
	})
	if err != nil {
		panic("testclockcheck: reading the allow files: " + err.Error())
	}
	return out
}

func parseAllowed(text string) []Entry {
	var out []Entry
	for _, line := range strings.Split(text, "\n") {
		if line == "" {
			continue
		}
		f := strings.SplitN(line, "\t", 3)
		for len(f) < 3 {
			f = append(f, "")
		}
		out = append(out, Entry{Dir: dirOf(f[0]), Func: f[1], Reason: f[2]})
	}
	return out
}

// dirOf turns an old-style entry that names a file (internal/web/a_test.go)
// into its package directory; a directory stays as it is.
func dirOf(p string) string {
	if strings.HasSuffix(p, ".go") {
		return path.Dir(p)
	}
	return p
}
