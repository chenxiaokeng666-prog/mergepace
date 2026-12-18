package route

import (
	"context"
	"time"
)

// A task with no Paths line (and none kept, #4123) waits a little while a
// planner can write them (Paths optional, #6186, step 3a): next_task skips
// it and the queue shows "Working out files for <task>…", never a Needs-you
// item. The wait ends after pathsWaitFor, or at once when no planner can
// start (PlannerCanStart nil or false), and the task is handed out as before
// with the "no Paths line" reason. Paths a person typed or picked are used
// as given: such a task is never held.
//
// The wait counts from the task's Order, the time it was written or added,
// which its source saves: a restart or a second server copy agrees, and
// nothing is kept in memory.

// pathsWaitFor is the longest a task with no Paths waits for a planner.
const pathsWaitFor = 60 * time.Minute

// pathsWaitReason is a waiting task's Skip.With and Queued.WaitsFor.
func pathsWaitReason(ref string) string {
	return "Working out files for " + ref + "…"
}

// WaitsForPaths reports whether q waits for a planner to write its Paths
// (the queue's "Working out files…"): the dispatcher starts the planner for
// it (#6247).
func (q Queued) WaitsForPaths() bool {
	return q.pathsWait
}

// pathsWaiting says whether t waits for a planner to write its Paths at now:
// it has no Paths line and no kept paths, and the wait hasn't run out.
func pathsWaiting(t Task, now time.Time) bool {
	if !t.NoPathsLine() || t.Order.IsZero() {
		return false
	}
	return now.Before(t.Order.Add(pathsWaitFor))
}

// markPathsWait sets pathsWait on the tasks that wait for a planner. It asks
// PlannerCanStart (once, and only when a task could wait) so a nil or false
// answer changes nothing. The list read is cloned only when a task is marked.
func (r *Router) markPathsWait(ctx context.Context, repo string, tasks []Task) []Task {
	if r.PlannerCanStart == nil {
		return tasks
	}
	now := r.now()
	var out []Task
	asked, can := false, false
	for i, t := range tasks {
		if !pathsWaiting(t, now) {
			continue
		}
		if !asked {
			asked, can = true, r.PlannerCanStart(ctx, repo)
		}
		if !can {
			return tasks
		}
		if out == nil {
			out = append([]Task(nil), tasks...)
		}
		out[i].pathsWait = true
	}
	if out == nil {
		return tasks
	}
	return out
}
