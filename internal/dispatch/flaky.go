package dispatch

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// FlakyWindow is how far back a flaky failure on main still counts for the
// start texts ("probably flaky", "flaky before"): docs/design/launch/README.md,
// "Flaky tests don't stop the team".
const FlakyWindow = 7 * 24 * time.Hour

// FlakyKnown is a job that failed and then passed on one commit of main
// (a `flaky` event), with the test names when they were known. Without
// test names the job is the unit ("matched by job only").
type FlakyKnown struct {
	Job   string
	Tests []string
}

// FailedJob is a CI job that failed on a head, with the failing test names
// when they were known (none: the job is the unit).
type FailedJob struct {
	Name  string
	Tests []string
}

// maxFlakyNames is the most names a start text lists.
const maxFlakyNames = 3

// flakyMatch reports whether failed job j was flaky as k, and how: the
// test names both have in common, or, when either side has no test names,
// the job alone (jobOnly).
func flakyMatch(k FlakyKnown, j FailedJob) (names []string, jobOnly, ok bool) {
	if k.Job == "" || k.Job != j.Name {
		return nil, false, false
	}
	if len(k.Tests) == 0 || len(j.Tests) == 0 {
		return []string{j.Name}, true, true
	}
	for _, t := range j.Tests {
		if slices.Contains(k.Tests, t) {
			names = append(names, t)
		}
	}
	return names, false, len(names) > 0
}

// flakyBefore names what in failed was flaky on main before: the tests (or,
// without test names, the jobs) that failed and then passed on one commit.
// Empty when nothing was.
func flakyBefore(known []FlakyKnown, failed []FailedJob) (names []string, jobOnly bool) {
	for _, j := range failed {
		for _, k := range known {
			n, only, ok := flakyMatch(k, j)
			if !ok {
				continue
			}
			for _, x := range n {
				if !slices.Contains(names, x) {
					names = append(names, x)
				}
			}
			jobOnly = jobOnly || only
		}
	}
	return names, jobOnly
}

// probablyFlaky says whether every job that failed (and, where both sides
// know them, every failing test) was flaky on main in the window: then the
// failure is probably not from the pull request. failed must be all of the
// head's failures (none known: false). names are the tests, or the jobs
// without test names; jobOnly is true when any match was by job alone.
func probablyFlaky(known []FlakyKnown, failed []FailedJob) (names []string, jobOnly, ok bool) {
	if len(failed) == 0 {
		return nil, false, false
	}
	for _, j := range failed {
		covered := map[string]bool{}
		any, jobLevel := false, false
		for _, k := range known {
			n, only, m := flakyMatch(k, j)
			if !m {
				continue
			}
			any = true
			jobLevel = jobLevel || only
			for _, x := range n {
				covered[x] = true
			}
		}
		if !any {
			return nil, false, false
		}
		switch {
		case jobLevel:
			jobOnly = true
			names = appendNew(names, j.Name)
		default:
			for _, t := range j.Tests {
				if !covered[t] {
					return nil, false, false
				}
				names = appendNew(names, t)
			}
		}
	}
	return names, jobOnly, true
}

func appendNew(list []string, s string) []string {
	if slices.Contains(list, s) {
		return list
	}
	return append(list, s)
}

// flakyList is names for a start text: the first few, then "and N more".
func flakyList(names []string) string {
	if len(names) > maxFlakyNames {
		return strings.Join(names[:maxFlakyNames], ", ") + fmt.Sprintf(" and %d more", len(names)-maxFlakyNames)
	}
	return strings.Join(names, ", ")
}

// fixMainFlakyNote is added to the fixer's start text when the failing
// test (or job) was flaky on main before.
func fixMainFlakyNote(known []FlakyKnown, failed []FailedJob) string {
	names, jobOnly := flakyBefore(known, failed)
	if len(names) == 0 {
		return ""
	}
	what, by := "This test was flaky before", ""
	if jobOnly {
		what, by = "This job was flaky before", " (matched by job only)"
	}
	return fmt.Sprintf(" %s: %s%s. Make it reliable, don't just retry it.", what, flakyList(names), by)
}

// ciFailingFlakyNote is added to rule 6's start text when the pull
// request's CI failed only in tests (or jobs) that were flaky on main in
// the last 7 days.
func ciFailingFlakyNote(known []FlakyKnown, failed []FailedJob) string {
	names, jobOnly, ok := probablyFlaky(known, failed)
	if !ok {
		return ""
	}
	by := ""
	if jobOnly {
		by = " (matched by job only)"
	}
	return fmt.Sprintf(" It is probably flaky: %s failed and then passed on one commit of main in the last 7 days%s. Run it again, or make the test reliable; don't change the pull request's code for it.", flakyList(names), by)
}
