package dispatch

import "fmt"

// maxPathsStarts is the most paths starts one task gets.
const maxPathsStarts = 2

// pathsRuns is the paths starts a task has had: n of them, and whether one
// is still running.
type pathsRuns struct {
	n       int
	running bool
}

// paths is rule 3b for a task with no Paths (Paths optional, #6186): one
// planner for each ready task the router holds while a planner can write its
// Paths (f.PathsHeld), the one held longest first, after the questions and
// before plans. A task gets a second start when the first ended and it still has no Paths (a task in f.PathsHeld has none), and after two it is held for a person: starts are read from the start
// records (the last day's, and a task is held an hour at most), so a restart
// or a second server copy never repeats one. It counts toward the day's
// planner starts and waits for the one planner at a time like the others
// (planner checks that before it gets here). used is the planner starts made
// today, daily the most a day and done the paths starts made, by task. It
// reports whether it started a planner or held, so later planner work waits.
func (d *decider) paths(used, daily int, done map[string]pathsRuns) bool {
	f := d.f
	if f.PathsUnread {
		d.holdReason(HeldFactsUnread, 0, "", "Couldn't read which tasks wait for their files to be worked out, so no planner is started for them this run; Mergepace reads them again next run.")
		return true
	}
	var pick *PlannerQuestion
	for i := range f.PathsHeld {
		p := &f.PathsHeld[i]
		r := done[p.Ref]
		if p.Ref == "" || r.running {
			continue
		}
		if r.n >= maxPathsStarts {
			d.holdReason(HeldNeedsPerson, 0, p.Ref, fmt.Sprintf("The planner couldn't work out %s's files twice: add its Paths line.", p.Ref))
			continue
		}
		if pick == nil || p.At.Before(pick.At) {
			pick = p // the longest waiting first
		}
	}
	if pick == nil {
		return false
	}
	if used >= daily {
		d.holdReason(HeldDailyLimit, 0, "", fmt.Sprintf("%d planner runs today wrote no task (the most a day is %d): working out the files of %s waits.", used, daily, pick.Ref))
		return true
	}
	d.start(StartRequest{
		Role:   RolePlanner,
		Rule:   RulePaths,
		Task:   pick.Ref,
		Head:   pick.Ref,
		Tier:   TierStandard,
		Reason: fmt.Sprintf("Mergepace started you: %s in %s has no Paths line: write its Paths.", pick.Ref, f.Repo),
	})
	return true
}
