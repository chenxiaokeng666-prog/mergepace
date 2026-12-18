// Package prchecks is the pull request checklist on the merge rules check
// (#6108): from a pull request's changed files alone it says which of a
// test, a docs change and a change note it is missing. It works for any
// language: each line is a list of path patterns (internal/match) a
// repository can set, with defaults from common conventions.
//
// The checklist only reports. It never changes a merge decision, reads
// nothing from the git host and asks nothing of an AI. The pull request's
// description is outside text: only the fixed lines "Tests: none",
// "Docs: none" and "Change note: none" are read from it, each clearing its
// own line of the checklist and nothing else.
package prchecks

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/mergepace/mergepace/internal/match"
	"github.com/mergepace/mergepace/internal/plaintext"
)

// Line is one line of the checklist.
type Line string

// The lines, in the order the check shows them.
const (
	Tests      Line = "tests"
	Docs       Line = "docs"
	ChangeNote Line = "change_note"
)

// Lines are the lines in the order the check shows them.
var Lines = []Line{Tests, Docs, ChangeNote}

// Default patterns, from common conventions, so most repositories change
// nothing. They are written with "**/" so they match in any folder.
var (
	// DefaultCode are the source files of common languages.
	DefaultCode = []string{
		"**/*.go", "**/*.py", "**/*.js", "**/*.jsx", "**/*.mjs", "**/*.cjs", "**/*.ts", "**/*.tsx",
		"**/*.rb", "**/*.java", "**/*.kt", "**/*.kts", "**/*.scala", "**/*.rs", "**/*.c", "**/*.h",
		"**/*.cc", "**/*.cpp", "**/*.hpp", "**/*.cs", "**/*.php", "**/*.swift", "**/*.m", "**/*.ex",
		"**/*.exs", "**/*.erl", "**/*.dart", "**/*.lua", "**/*.sh", "**/*.vue", "**/*.svelte", "**/*.html",
	}
	// DefaultTests are test files in Go, Python, JavaScript, TypeScript,
	// Ruby and Java layouts.
	DefaultTests = []string{
		"**/*_test.*", "**/*.test.*", "**/*.spec.*", "**/*_spec.*", "**/test_*",
		"**/tests/**", "**/test/**", "**/spec/**", "**/__tests__/**",
	}
	// DefaultDocs are a docs folder and documents anywhere.
	DefaultDocs = []string{"docs/**", "**/*.md", "**/*.mdx", "**/*.rst"}
	// DefaultChangeNote is empty: a repository with no change-note files
	// set doesn't get that line, since telling whether it keeps a
	// changelog would need a read of its files.
	DefaultChangeNote = []string{}
)

// Limits on a pattern list.
const (
	MaxPatterns   = 100
	MaxPatternLen = 300
	// maxBody bounds how much of a description is read for the "none"
	// lines.
	maxBody = 64 << 10
)

// Settings is pr_checklist as a level, the settings file or a repository
// sets it. A field left unset (nil) follows the level above, or the
// default; an empty list is set, and matches nothing.
type Settings struct {
	// Enabled turns the whole checklist on or off (on by default).
	Enabled *bool `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	// Tests, Docs and ChangeNote turn each line on or off (on by default;
	// the change note shows only once ChangeNoteFiles has a pattern).
	Tests      *bool `yaml:"tests,omitempty" json:"tests,omitempty"`
	Docs       *bool `yaml:"docs,omitempty" json:"docs,omitempty"`
	ChangeNote *bool `yaml:"change_note,omitempty" json:"change_note,omitempty"`
	// The four pattern lists: code files, test files, docs files and
	// change-note files.
	CodeFiles       []string `yaml:"code_files" json:"code_files"`
	TestFiles       []string `yaml:"test_files" json:"test_files"`
	DocsFiles       []string `yaml:"docs_files" json:"docs_files"`
	ChangeNoteFiles []string `yaml:"change_note_files" json:"change_note_files"`
}

// lists are s's pattern lists with their keys, in order.
func (s *Settings) lists() []struct {
	key  string
	list *[]string
} {
	return []struct {
		key  string
		list *[]string
	}{{"code_files", &s.CodeFiles}, {"test_files", &s.TestFiles}, {"docs_files", &s.DocsFiles}, {"change_note_files", &s.ChangeNoteFiles}}
}

// IsZero is whether s sets nothing.
func (s Settings) IsZero() bool {
	if s.Enabled != nil || s.Tests != nil || s.Docs != nil || s.ChangeNote != nil {
		return false
	}
	for _, l := range s.lists() {
		if *l.list != nil {
			return false
		}
	}
	return true
}

// Over is below's settings over s, field by field: each field below sets
// wins, and the rest stay as s has them. Neither is changed.
func (s Settings) Over(below Settings) Settings {
	out, b := s.Clone(), below.Clone()
	for _, p := range []struct{ from, to **bool }{{&b.Enabled, &out.Enabled}, {&b.Tests, &out.Tests}, {&b.Docs, &out.Docs}, {&b.ChangeNote, &out.ChangeNote}} {
		if *p.from != nil {
			*p.to = *p.from
		}
	}
	from, to := b.lists(), out.lists()
	for i := range from {
		if *from[i].list != nil {
			*to[i].list = *from[i].list
		}
	}
	return out
}

// Clone is a copy of s that shares nothing with it.
func (s Settings) Clone() Settings {
	out := Settings{}
	for _, p := range []struct{ from, to **bool }{{&s.Enabled, &out.Enabled}, {&s.Tests, &out.Tests}, {&s.Docs, &out.Docs}, {&s.ChangeNote, &out.ChangeNote}} {
		if *p.from != nil {
			v := **p.from
			*p.to = &v
		}
	}
	from, to := s.lists(), out.lists()
	for i := range from {
		if *from[i].list != nil {
			*to[i].list = append([]string{}, *from[i].list...)
		}
	}
	return out
}

// Problem says in plain words what is wrong with s, or nil: each list
// holds at most MaxPatterns patterns, none empty, longer than
// MaxPatternLen or with hidden characters.
func (s Settings) Problem() error {
	for _, l := range s.lists() {
		if err := listProblem(l.key, *l.list); err != nil {
			return err
		}
	}
	return nil
}

func listProblem(key string, list []string) error {
	if len(list) > MaxPatterns {
		return fmt.Errorf("pr_checklist.%s can list at most %d patterns. Remove some, then save", key, MaxPatterns)
	}
	for _, p := range list {
		switch {
		case strings.TrimSpace(p) == "":
			return fmt.Errorf("pr_checklist.%s has an empty pattern. Remove it, then save", key)
		case len(p) > MaxPatternLen || !plaintext.Plain(p) || strings.ContainsAny(p, "\n\r\t"):
			return fmt.Errorf("pr_checklist.%s can't use %.40q: write a file pattern such as docs/** of at most %d characters", key, p, MaxPatternLen)
		}
	}
	return nil
}

// Clean is s with each list Mergepace can't use dropped, so it follows the
// level above or the default (an unreadable value counts as the default).
func (s Settings) Clean() Settings {
	out := s.Clone()
	for _, l := range out.lists() {
		if listProblem(l.key, *l.list) != nil {
			*l.list = nil
		}
	}
	return out
}

// Options is the checklist in force: which lines are on and the four
// pattern lists.
type Options struct {
	Tests, Docs, ChangeNote                    bool
	CodeFiles, TestFiles, DocsFiles, NoteFiles []string
}

// InForce is the checklist s gives: the defaults for what s leaves unset,
// and for a list Mergepace can't use.
func (s Settings) InForce() Options {
	s = s.Clean()
	on := func(b *bool) bool { return b == nil || *b }
	list := func(l, def []string) []string {
		if l == nil {
			return slices.Clone(def)
		}
		return slices.Clone(l)
	}
	o := Options{
		CodeFiles: list(s.CodeFiles, DefaultCode), TestFiles: list(s.TestFiles, DefaultTests),
		DocsFiles: list(s.DocsFiles, DefaultDocs), NoteFiles: list(s.ChangeNoteFiles, DefaultChangeNote),
	}
	if on(s.Enabled) {
		o.Tests, o.Docs, o.ChangeNote = on(s.Tests), on(s.Docs), on(s.ChangeNote)
	}
	return o
}

// Said is which lines a pull request's description clears with a fixed
// "none" line ("Tests: none, wording only").
type Said map[Line]bool

// sayWords are the fixed starts of the "none" lines.
var sayWords = map[Line][]string{
	Tests:      {"tests: none", "test: none"},
	Docs:       {"docs: none", "doc: none"},
	ChangeNote: {"change note: none", "changelog: none"},
}

// SaidIn reads the "none" lines from body, a pull request's description
// (outside text): a line that starts, after spaces and a list mark, with
// "Tests: none", "Docs: none" or "Change note: none" (any case), followed
// by the end of the line or anything but a letter or digit. Nothing else
// in body is read.
func SaidIn(body string) Said {
	if len(body) > maxBody {
		body = body[:maxBody]
	}
	said := Said{}
	for line := range strings.Lines(body) {
		l := strings.ToLower(strings.TrimLeft(line, " \t-*+>"))
		for _, k := range Lines {
			for _, w := range sayWords[k] {
				rest, ok := strings.CutPrefix(l, w)
				if !ok {
					continue
				}
				if r := []rune(strings.TrimRight(rest, "\r\n")); len(r) == 0 || !unicode.IsLetter(r[0]) && !unicode.IsDigit(r[0]) {
					said[k] = true
				}
			}
		}
	}
	return said
}

// Item is one line the checklist shows: what is missing and what to do.
type Item struct {
	Line Line
	Text string
}

// The words of each line.
var texts = map[Line]string{
	Tests:      `This changes code but no test file. Add a test, or say in the pull request why none is needed, in a line such as "Tests: none, wording only".`,
	Docs:       `This changes code but no docs file. Update the docs that describe it, or say in the pull request why none is needed, in a line such as "Docs: none, nothing people see changes".`,
	ChangeNote: `This changes code but adds no change note. Add one, or say in the pull request why none is needed, in a line such as "Change note: none, an internal change".`,
}

// ErrPartial is why Check says nothing: the code host listed fewer files
// than the pull request changes, so a missing file may only be unlisted.
var ErrPartial = errors.New("not every changed file was listed")

// Check is the checklist for a pull request that changes files (as listed
// by the code host; partial when the list was cut short), under o, with
// the lines its description cleared (said). A file counts first as a
// change note, then as a test, then as docs, and only then as code. It
// lists nothing (and ErrPartial) when the list was cut short: a report
// that a file is missing could be wrong.
func Check(o Options, files []string, partial bool, said Said) ([]Item, error) {
	if !o.Tests && !o.Docs && !o.ChangeNote {
		return nil, nil
	}
	if partial {
		return nil, ErrPartial
	}
	code, tests, docs, notes := match.CompileSet(o.CodeFiles), match.CompileSet(o.TestFiles), match.CompileSet(o.DocsFiles), match.CompileSet(o.NoteFiles)
	var hasCode, hasTest, hasDocs, hasNote bool
	for _, f := range files {
		f = strings.TrimPrefix(f, "/")
		switch {
		case notes.Any(f):
			hasNote = true
		case tests.Any(f):
			hasTest = true
		case docs.Any(f):
			hasDocs = true
		case code.Any(f):
			hasCode = true
		}
	}
	if !hasCode {
		return nil, nil
	}
	var out []Item
	add := func(l Line, on, has bool) {
		if on && !has && !said[l] {
			out = append(out, Item{Line: l, Text: texts[l]})
		}
	}
	add(Tests, o.Tests, hasTest)
	add(Docs, o.Docs, hasDocs)
	add(ChangeNote, o.ChangeNote && len(o.NoteFiles) > 0, hasNote)
	return out, nil
}
