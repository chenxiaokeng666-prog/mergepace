package dispatch

import (
	"fmt"
	"strings"
	"unicode"
)

// Most failing jobs, and tests per job, a fixer's start text names (#6640);
// the rest are counted.
const (
	maxFailingJobs  = 5
	maxFailingTests = 5
	maxFailingName  = 120
)

// failingNote is added to a CI fixer's start text: the jobs and tests that
// failed on the head, as the code host reported them (#6640). A builder's
// git access can only push, so it can't read check runs or logs itself:
// without this it was told only "CI is failing" and guessed. Names are
// outside text (from the code host): they're cut to one line each, with
// backticks removed, and shown as names only. Empty with nothing read.
func failingNote(failed []FailedJob) string {
	if len(failed) == 0 {
		return " Mergepace has no list of the failing jobs: run the repository's own CI script locally to find them."
	}
	var jobs []string
	for i, j := range failed {
		if i == maxFailingJobs {
			jobs = append(jobs, fmt.Sprintf("and %d more", len(failed)-i))
			break
		}
		s := "`" + plainName(j.Name) + "`"
		if len(j.Tests) > 0 {
			var tests []string
			for k, t := range j.Tests {
				if k == maxFailingTests {
					tests = append(tests, fmt.Sprintf("and %d more", len(j.Tests)-k))
					break
				}
				tests = append(tests, plainName(t))
			}
			s += " (" + strings.Join(tests, ", ") + ")"
		}
		jobs = append(jobs, s)
	}
	return " Failing: " + strings.Join(jobs, ", ") + ". Start there."
}

// plainName is a job or test name on one line: control characters and
// backticks dropped, at most maxFailingName characters.
func plainName(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '`' || unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > maxFailingName {
		s = string(r[:maxFailingName]) + "…"
	}
	if s == "" {
		s = "(no name)"
	}
	return s
}
