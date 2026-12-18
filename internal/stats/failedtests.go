package stats

import (
	"regexp"
	"strconv"
	"strings"
)

// FailedTest is one test a CI job's log names as failed. The log is outside
// text: it is read as data only, never run and never put in a rule.
type FailedTest struct {
	// Name is the test's name as its runner printed it, e.g. TestA/sub.
	Name string
	// File and Line are where the failure was reported, when the log says;
	// otherwise both are empty or zero.
	File string
	Line int
}

const (
	// failedTestsMaxBytes is how much of a log is read.
	failedTestsMaxBytes = 1 << 20
	// failedTestsMax is the most tests returned.
	failedTestsMax = 20
)

var (
	// Go: "--- FAIL: TestA/sub (0.00s)", indented for subtests.
	goFailRe = regexp.MustCompile(`^\s*--- FAIL: (\S+)`)
	// pytest's short summary: "FAILED tests/test_a.py::test_b - message".
	pyFailRe = regexp.MustCompile(`^FAILED ([\w./-]+\.py)::(\S+)`)
	// jest: "  ● Suite › test name" (its "● Console" is output, not a failure).
	// Go's run lines (verbose): "=== RUN", "--- PASS:" and "--- SKIP:".
	goRunRe    = regexp.MustCompile(`^\s*(?:=== RUN|--- (?:PASS|SKIP)):`)
	jestFailRe = regexp.MustCompile(`^\s*● (.+)$`)
	// A location line: "    a_test.go:12: message" (Go) or
	// "tests/test_a.py:12: AssertionError" (pytest).
	locRe = regexp.MustCompile(`^\s*([\w./-]+\.(?:go|py)):(\d+)(?::|\s|$)`)
	// A jest stack frame: "    at Object.<anonymous> (src/a.test.js:12:5)".
	jestLocRe = regexp.MustCompile(`\(([\w./-]+\.(?:jsx?|tsx?|mjs)):(\d+):\d+\)`)
)

// FailedTests names the tests that failed in a CI job's log: Go's
// "--- FAIL:" lines, pytest's "FAILED" summary and jest's "●" headers, with
// the file and line of the first location each one reports. It reads at most
// the first 1 MiB of the log and returns at most 20 tests, in the order seen,
// without duplicates. It returns nil when the log names none.
func FailedTests(log string) []FailedTest {
	if len(log) > failedTestsMaxBytes {
		log = log[:failedTestsMaxBytes]
	}
	var out []FailedTest
	seen := map[string]bool{}
	// cur is the index in out of the test that the location lines below it
	// belong to, or -1 when none is waiting for one. In a verbose Go run the
	// log comes before the "--- FAIL:" line, so the first location seen before
	// any result line of the current test is kept in pend and given to the
	// next Go failure.
	cur := -1
	headed := false // a failure line was seen since the last run line
	var pend struct {
		file, line string
		ok         bool
	}
	// add records a test, unless it is a duplicate or the list is full.
	add := func(t FailedTest) bool {
		key := t.Name + "\x00" + t.File
		if seen[key] {
			cur = -1
			return false
		}
		seen[key] = true
		out = append(out, t)
		cur = len(out) - 1
		return true
	}
	// set gives test i its location, if it has none yet and the file agrees.
	set := func(i int, file, num string) bool {
		if out[i].Line != 0 || (out[i].File != "" && out[i].File != file) {
			return false
		}
		n, err := strconv.Atoi(num)
		if err != nil || n <= 0 {
			return false
		}
		out[i].File = file
		out[i].Line = n
		return true
	}
	location := func(file, num string) {
		if cur >= 0 && set(cur, file, num) {
			cur = -1
			return
		}
		if !headed && !pend.ok {
			pend.file, pend.line, pend.ok = file, num, true
		}
	}

	for _, line := range strings.Split(log, "\n") {
		if len(out) >= failedTestsMax {
			break
		}
		line = strings.TrimSuffix(line, "\r")
		switch {
		case goRunRe.MatchString(line):
			cur, pend.ok, headed = -1, false, false
		case goFailRe.MatchString(line):
			name := goFailRe.FindStringSubmatch(line)[1]
			headed = true
			if add(FailedTest{Name: name}) && pend.ok {
				set(len(out)-1, pend.file, pend.line)
				cur = -1
			}
			pend.ok = false
		case pyFailRe.MatchString(line):
			m := pyFailRe.FindStringSubmatch(line)
			add(FailedTest{Name: m[2], File: m[1]})
			cur, pend.ok = -1, false
		case jestFailRe.MatchString(line):
			name := strings.TrimSpace(jestFailRe.FindStringSubmatch(line)[1])
			cur, pend.ok = -1, false
			if name != "Console" {
				add(FailedTest{Name: name})
			}
		default:
			if m := locRe.FindStringSubmatch(line); m != nil {
				location(m[1], m[2])
			} else if m := jestLocRe.FindStringSubmatch(line); m != nil {
				location(m[1], m[2])
			}
		}
	}
	return out
}
