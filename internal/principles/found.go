package principles

import (
	"slices"
	"strings"
	"time"
)

// language is one language's code and test-file naming: its code patterns
// and its test patterns, the most common first. Adding a language is adding
// one value to languages.
type language struct {
	code  []string
	tests []string
}

var languages = []language{
	{code: []string{"**/*.go"}, tests: []string{"**/*_test.go"}},
	{code: []string{"**/*.ts", "**/*.tsx"},
		tests: []string{"**/*.test.ts", "**/*.test.tsx", "**/*.spec.ts", "**/*.spec.tsx", "**/__tests__/**"}},
	{code: []string{"**/*.js", "**/*.jsx"},
		tests: []string{"**/*.test.js", "**/*.test.jsx", "**/*.spec.js", "**/*.spec.jsx", "**/__tests__/**"}},
	{code: []string{"**/*.py"}, tests: []string{"**/test_*.py", "**/*_test.py", "**/tests/**/*.py"}},
	{code: []string{"**/*.rb"}, tests: []string{"**/*_spec.rb", "**/*_test.rb"}},
	{code: []string{"**/*.java"}, tests: []string{"**/src/test/**/*.java", "**/*Test.java"}},
}

// FindPatterns finds code and test pattern pairs from a repository's own
// files: the default branch's file paths (slash-separated, no leading
// slash), never a pull request's own, so a pull request can't change what
// is found for itself. A language counts when the repository has one of its
// code files; its test patterns are the ones the repository's files use,
// or the most common one when none does yet. The result is in languages'
// order and holds no repeats; code_without_tests adds the check's own
// Pairs to it.
func FindPatterns(defaultBranchFiles []string) []Pair {
	var out []Pair
	for _, l := range languages {
		codeSeen := make([]bool, len(l.code))
		testSeen := make([]bool, len(l.tests))
		for _, f := range defaultBranchFiles {
			f = strings.TrimPrefix(f, "/")
			for i, p := range l.code {
				if !codeSeen[i] && anyExact([]string{p}, f) {
					codeSeen[i] = true
				}
			}
			for i, p := range l.tests {
				if !testSeen[i] && anyExact([]string{p}, f) {
					testSeen[i] = true
				}
			}
		}
		var tests []string
		for i, p := range l.tests {
			if testSeen[i] {
				tests = append(tests, p)
			}
		}
		if len(tests) == 0 {
			tests = l.tests[:1]
		}
		for i, c := range l.code {
			if !codeSeen[i] {
				continue
			}
			for _, t := range tests {
				out = append(out, Pair{Code: c, Test: t})
			}
		}
	}
	return out
}

// Patterns is the code and test patterns a repository's code_without_tests
// uses (docs/design/projects, "Rule checks (no AI)"; #3677): Code and Tests
// are in force; Waiting are test patterns found on the default branch
// since, which count only once an admin accepts them, as counting more
// files as tests could let a pull request pass that failed before
// ("Looser:"). Decided is what admins accepted or ignored, newest last, so
// an ignored pattern isn't asked about again. It is saved per repository,
// so a restart or another server copy keeps the same ones.
type Patterns struct {
	Code    []string   `json:"code"`
	Tests   []string   `json:"tests"`
	Waiting []string   `json:"waiting,omitempty"`
	Decided []Decision `json:"decided,omitempty"`
}

// Decision is an admin's answer to a waiting test pattern: accepted (it
// counts as tests from then on) or ignored, by whom (their login) and when.
type Decision struct {
	Test     string    `json:"test"`
	Accepted bool      `json:"accepted"`
	By       string    `json:"by"`
	At       time.Time `json:"at"`
}

const (
	// MostWaiting bounds the test patterns waiting at once; one found past
	// it waits for the next read after an answer (it isn't used before).
	MostWaiting = 20
	// mostDecided bounds the answers kept; past it the oldest go first,
	// and an ignored pattern they held may be asked about again.
	mostDecided = 50
)

// Empty is whether no code pattern is in force, so no pull request can
// fail code_without_tests on found patterns alone (a check's own Pairs
// still can).
func (p Patterns) Empty() bool { return len(p.Code) == 0 }

// Merge adds found, the patterns found on the default branch just now
// (FindPatterns), to p, the patterns saved before (have false: none). The
// first find (none saved) is kept as found. After that a newly found code
// pattern is in force at once (stricter), and a newly found test pattern
// waits for an admin (looser), unless an admin ignored it: also when the
// saved patterns hold no code pattern, as a check's own Pairs could fail
// a pull request before and a new test pattern could let it pass (#3787).
// A pattern no longer found stays: dropping a code pattern would be
// looser, and a test pattern dropped and found again would only be asked
// about again. changed is whether p changed.
func (p Patterns) Merge(found []Pair, have bool) (next Patterns, changed bool) {
	next = p.clone()
	if !have {
		for _, f := range found {
			next.Code = addNew(next.Code, f.Code)
			next.Tests = addNew(next.Tests, f.Test)
		}
		next.Waiting = slices.DeleteFunc(next.Waiting, func(t string) bool { return slices.Contains(next.Tests, t) })
		return next, true
	}
	for _, f := range found {
		next.Code = addNew(next.Code, f.Code)
		if f.Test == "" || slices.Contains(next.Tests, f.Test) || slices.Contains(next.Waiting, f.Test) || next.ignored(f.Test) {
			continue
		}
		if len(next.Waiting) < MostWaiting {
			next.Waiting = append(next.Waiting, f.Test)
		}
	}
	return next, !next.same(p)
}

// Accept puts the waiting test pattern test in force, recording who and
// when; false when test isn't waiting (already answered, or never found).
func (p Patterns) Accept(test, by string, at time.Time) (Patterns, bool) {
	return p.decide(test, true, by, at)
}

// Ignore drops the waiting test pattern test without putting it in force,
// recording who and when, so it isn't asked about again; false when test
// isn't waiting.
func (p Patterns) Ignore(test, by string, at time.Time) (Patterns, bool) {
	return p.decide(test, false, by, at)
}

func (p Patterns) decide(test string, accept bool, by string, at time.Time) (Patterns, bool) {
	i := slices.Index(p.Waiting, test)
	if i < 0 {
		return p, false
	}
	next := p.clone()
	next.Waiting = slices.Delete(next.Waiting, i, i+1)
	if accept {
		next.Tests = addNew(next.Tests, test)
	}
	next.Decided = append(next.Decided, Decision{Test: test, Accepted: accept, By: by, At: at.UTC()})
	if over := len(next.Decided) - mostDecided; over > 0 {
		next.Decided = next.Decided[over:]
	}
	return next, true
}

// Pairs is what code_without_tests reads from p (Input.Found): the code
// and test patterns in force, never the waiting ones. Only the two lists
// count there, not which code goes with which test, so they are paired in
// order; a shorter list is filled with "", which matches no file (no test
// pattern in force: every code change fails).
func (p Patterns) Pairs() []Pair {
	n := max(len(p.Code), len(p.Tests))
	out := make([]Pair, n)
	for i := range out {
		if i < len(p.Code) {
			out[i].Code = p.Code[i]
		}
		if i < len(p.Tests) {
			out[i].Test = p.Tests[i]
		}
	}
	return out
}

func (p Patterns) ignored(test string) bool {
	for _, d := range p.Decided {
		if d.Test == test && !d.Accepted {
			return true
		}
	}
	return false
}

func (p Patterns) clone() Patterns {
	return Patterns{Code: slices.Clone(p.Code), Tests: slices.Clone(p.Tests), Waiting: slices.Clone(p.Waiting), Decided: slices.Clone(p.Decided)}
}

func (p Patterns) same(o Patterns) bool {
	return slices.Equal(p.Code, o.Code) && slices.Equal(p.Tests, o.Tests) && slices.Equal(p.Waiting, o.Waiting) && slices.Equal(p.Decided, o.Decided)
}

func addNew(list []string, s string) []string {
	if s == "" || slices.Contains(list, s) {
		return list
	}
	return append(list, s)
}
