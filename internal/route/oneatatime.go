package route

import (
	"strconv"

	"github.com/mergepace/mergepace/internal/lease"
)

// One pull request at a time (routing.one_at_a_time; stats design,
// "Suggestions that act"): the files or globs listed there are changed by
// one open agent pull request at a time. next_task doesn't hand out a task
// whose Paths match a listed entry while an open agent pull request changes
// a file that entry matches, even where the task's own Paths and that pull
// request's files don't overlap (a listed glob counts as one file). A task
// without Paths is unaffected, and nothing is said to agents beyond the
// usual skip.

// SkipOneAtATime is a Skip.Kind and the code of its task_held: the task
// waits because an open agent pull request changes a file listed under
// routing.one_at_a_time.
const SkipOneAtATime = "one_at_a_time"

// oneAtATimeSkip is the skip for t when an entry of list matches t's Paths
// and an open agent pull request of inFlight changes a file that entry
// matches: the first such entry, pull request and file, in list order. ok
// is false when none holds it.
func oneAtATimeSkip(t Task, inFlight []InFlight, list []string) (Skip, bool) {
	if len(t.Paths) == 0 || len(list) == 0 {
		return Skip{}, false
	}
	for _, e := range list {
		if len(lease.OverlapAny(t.Paths, []string{e})) == 0 {
			continue
		}
		for _, f := range inFlight {
			if !f.agent || f.PR == 0 || f.doneBy != 0 {
				continue // people's pull requests, claims and work done elsewhere don't count
			}
			for _, file := range f.Paths {
				if !lease.Overlap(e, file) {
					continue
				}
				n := "#" + strconv.Itoa(f.PR)
				return Skip{Task: t.Ref, With: "PR #" + strconv.Itoa(f.PR) + " changes " + file + ", which only one pull request at a time changes",
					Conflicts: []string{file}, Kind: SkipOneAtATime, Blockers: []string{n}, pr: f.PR}, true
			}
		}
	}
	return Skip{}, false
}
