// Package pathsuggest suggests a task's Paths line from the task's text and
// the repository's tree. It does no I/O, no network calls and no AI calls:
// the tree is passed in, and the answer is only a suggestion. Nothing here
// sets a task's paths; whoever wires it in asks a person with write access.
package pathsuggest

import (
	"path"
	"slices"
	"strings"
)

const (
	// MaxPaths is the most paths a suggestion has.
	MaxPaths = 10
	// MaxText is how much of the text (title and body together) is read.
	MaxText = 64 << 10
)

// Suggest returns the files and folders that title and body name and that
// exist in the tree (folders and files as the repository lists them, with
// no leading or trailing slash), as Paths entries: a file is its own path,
// with its test file when one sits next to it (foo.go, foo_test.go); a
// folder is folder/**. Names not in the tree are dropped. The order follows
// the text (title first) and at most MaxPaths are returned. With nothing
// found it returns nil: it never guesses.
func Suggest(title, body string, folders, files []string) []string {
	text := title + "\n" + body
	if len(text) > MaxText {
		text = text[:MaxText]
	}
	folderSet := make(map[string]bool, len(folders))
	for _, f := range folders {
		folderSet[clean(f)] = true
	}
	fileSet := make(map[string]bool, len(files))
	byBase := map[string][]string{}
	for _, f := range files {
		f = clean(f)
		fileSet[f] = true
		byBase[path.Base(f)] = append(byBase[path.Base(f)], f)
	}

	var hits []string // folders as "dir/**", files as their path
	seen := map[string]bool{}
	add := func(p string) {
		if !seen[p] {
			seen[p] = true
			hits = append(hits, p)
		}
	}
	for _, tok := range strings.FieldsFunc(text, isSeparator) {
		p := clean(strings.Trim(tok, ".:;!?"))
		p = strings.TrimSuffix(strings.TrimSuffix(p, "/**"), "/*")
		if p == "" {
			continue
		}
		switch {
		case fileSet[p]:
			add(p)
			if t := testFile(p); fileSet[t] {
				add(t)
			}
		case folderSet[p] && strings.Contains(strings.Trim(tok, ".:;!?"), "/"):
			add(p + "/**")
		case !strings.Contains(p, "/") && len(byBase[p]) == 1:
			// A bare file name that only one file in the tree has.
			f := byBase[p][0]
			add(f)
			if t := testFile(f); fileSet[t] {
				add(t)
			}
		}
	}

	// A file under a suggested folder is already covered.
	var out []string
	for _, h := range hits {
		if !strings.HasSuffix(h, "/**") && slices.ContainsFunc(hits, func(o string) bool {
			return strings.HasSuffix(o, "/**") && strings.HasPrefix(h, strings.TrimSuffix(o, "**"))
		}) {
			continue
		}
		out = append(out, h)
		if len(out) == MaxPaths {
			break
		}
	}
	return out
}

// isSeparator splits text into candidate names: white space and the quotes,
// brackets and commas that wrap a name in prose or Markdown.
func isSeparator(r rune) bool {
	return strings.ContainsRune(" \t\n\r`\"'()[]{}<>,", r)
}

// clean turns a name into the tree's form: slashes forward, no leading ./
// or /, no trailing /.
func clean(p string) string {
	p = strings.ReplaceAll(p, `\`, "/")
	for strings.HasPrefix(p, "./") {
		p = p[2:]
	}
	return strings.Trim(p, "/")
}

// testFile is the test file that would sit next to file p: foo.go has
// foo_test.go.
func testFile(p string) string {
	ext := path.Ext(p)
	if ext == "" {
		return ""
	}
	return strings.TrimSuffix(p, ext) + "_test" + ext
}
