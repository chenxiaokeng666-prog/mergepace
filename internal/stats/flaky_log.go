package stats

import (
	"regexp"
	"strings"

	"github.com/mergepace/mergepace/internal/events"
)

// FlakyLogMaxTests is the most failing tests read from one job log.
const FlakyLogMaxTests = 20

var (
	goFail     = regexp.MustCompile(`^(\s*)--- FAIL: (\S+)`)
	goTestFile = regexp.MustCompile(`^\s+([A-Za-z0-9_./-]+_test\.go):\d+`)
	pytestFail = regexp.MustCompile(`^FAILED ([A-Za-z0-9_./-]+\.py)::(\S+)`)
	jestSuite  = regexp.MustCompile(`^FAIL\s+(?:\S+\s+)?([A-Za-z0-9_./-]+\.[jt]sx?)\b`)
	jestFail   = regexp.MustCompile(`^\s*● (.+?)\s*$`)
)

// FailedTestsFromLog names the tests that failed in a CI job's log lines
// (a Go "--- FAIL: Name" with the _test.go file its next lines name,
// pytest's "FAILED path::name", jest's "● suite › name"), each once, in
// order, at most FlakyLogMaxTests. The log is outside text: it only ever
// yields names and plain repository-relative files, never a rule, and a
// log with no such line gives none (the job alone stays the unit).
func FailedTestsFromLog(lines []string) []events.FailedTest {
	var out []events.FailedTest
	seen := map[string]int{}
	add := func(name, file string) int {
		name = strings.TrimSpace(name)
		if name == "" || len(name) > 200 {
			return -1
		}
		if i, ok := seen[name]; ok {
			if out[i].Path == "" {
				out[i].Path = events.SafeRepoFile(file)
			}
			return i
		}
		if len(out) == FlakyLogMaxTests {
			return -1
		}
		seen[name] = len(out)
		out = append(out, events.FailedTest{Name: name, Path: events.SafeRepoFile(file)})
		return len(out) - 1
	}
	cur, curIndent := -1, 0 // the last Go failure and its indentation
	jestFile := ""
	for _, l := range lines {
		l = strings.TrimRight(l, "\r")
		if m := goFail.FindStringSubmatch(l); m != nil {
			// A failing subtest prints under its parent: the parent
			// ("TestA") is the unit, so an indented one is left out
			// when its parent was named.
			if i := strings.IndexByte(m[2], '/'); i > 0 {
				if _, ok := seen[m[2][:i]]; ok {
					continue
				}
			}
			cur, curIndent = add(m[2], ""), len(m[1])
			continue
		}
		if m := goTestFile.FindStringSubmatch(l); m != nil && cur >= 0 && len(l)-len(strings.TrimLeft(l, " \t")) > curIndent {
			if out[cur].Path == "" {
				out[cur].Path = events.SafeRepoFile(m[1])
			}
			continue
		}
		if m := pytestFail.FindStringSubmatch(l); m != nil {
			add(m[2], m[1])
			continue
		}
		if m := jestSuite.FindStringSubmatch(l); m != nil {
			jestFile = m[1]
			continue
		}
		if m := jestFail.FindStringSubmatch(l); m != nil && jestFile != "" {
			add(m[1], jestFile)
		}
	}
	return out
}
