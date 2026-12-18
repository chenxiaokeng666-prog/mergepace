package route

// Start holds (#5876, #5898). The dispatcher starts a builder for new work
// only while a task is free, but a started run can take minutes to call
// next_task: in that gap another agent could take the task, and the run
// would end with none. So when a builder start for new work is saved, the
// first free task of its tier that no other start holds is held for it
// (HoldForStart), saved in the database (StartHoldStore) so a restart or
// another server copy sees it, until the start's window ends
// (StartHoldFor, the dispatcher's own call-in window).
//
//   - next_task from that start (its agent name ends with the start ID)
//     tries the held task first; any other agent's next_task passes over a
//     task held for another start, as over a claimed one.
//   - A hold never skips a rule: the held task goes out only when pick's
//     own checks (holdOf: After:, tier, files, set aside...) let it. When
//     they don't, the run is told why (heldNotGiven) and gets the next
//     free task, if any.
//   - The start's first next_task ends its hold, whatever the answer; a
//     hold never used ends with its window, and the task is free again.
//
// A hold only changes who gets a free task first: it never lets out a task
// that wasn't free, so it loosens no rule.

import (
	"cmp"
	"context"
	"strings"
	"time"

	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/lease"
)

// StartHoldFor is how long a task stays held for a start: the dispatcher's
// call-in window, after which the start no longer counts as on its way.
const StartHoldFor = launcher.CallInWindow

// startHoldIO bounds one read or write of the saved start holds.
const startHoldIO = 5 * time.Second

// StartHold is one task held for one start.
type StartHold struct {
	// Start is the start's ID ("s-7f3c01a9b2"), in lower case; Task the
	// task's ref ("#12").
	Start, Task string
	// Until is when the hold ends if the start hasn't called next_task.
	Until time.Time
}

// StartHoldStore keeps the start holds (*store.DB), so every server copy
// and a restart see the same ones.
type StartHoldStore interface {
	// SaveStartHold saves h in repo unless a hold live at now already has
	// h.Task, or h.Start already holds a task: ok is false then and
	// nothing changes.
	SaveStartHold(ctx context.Context, repo string, h StartHold, now time.Time) (ok bool, err error)
	// StartHolds reads repo's holds live at now (Until after it).
	StartHolds(ctx context.Context, repo string, now time.Time) ([]StartHold, error)
	// EndStartHold ends start's hold in repo; none is fine.
	EndStartHold(ctx context.Context, repo, start string) error
}

// HoldForStart holds a task for repo's builder start startID made at at for
// work of tier (launcher.Start.WorkTier; "" for any): the first task the
// queue counts as free (the same check next_task makes) whose tier is tier,
// that no other live start holds and whose Paths don't overlap one that
// does. It returns the task held, "" when none was (no free task, no store,
// or the window already over). Reads are the cached ones the dispatcher's
// facts just used: no extra call to the git host in the usual case.
func (r *Router) HoldForStart(ctx context.Context, repo, startID, tier string, at time.Time) (string, error) {
	startID = strings.ToLower(startID)
	if r.StartHolds == nil || startID == "" {
		return "", nil
	}
	now := r.now()
	until := at.Add(StartHoldFor)
	if !until.After(now) {
		return "", nil
	}
	q, err := r.Queue(ctx, repo)
	if err != nil {
		return "", err
	}
	rctx, cancel := context.WithTimeout(ctx, startHoldIO)
	live, err := r.StartHolds.StartHolds(rctx, repo, now)
	cancel()
	if err != nil {
		return "", err
	}
	taken := map[string]bool{}
	for _, h := range live {
		if h.Start == startID {
			return h.Task, nil // held already (the start was saved twice)
		}
		taken[h.Task] = true
	}
	var heldPaths []string
	for _, t := range q.Tasks {
		if taken[t.Ref] {
			heldPaths = append(heldPaths, t.Paths...)
		}
	}
	for _, t := range q.Tasks {
		if t.WaitsFor != "" || t.Ref == FixMainRef || taken[t.Ref] {
			continue
		}
		if tier != "" && cmp.Or(t.Tier, TierStandard) != tier {
			continue
		}
		if len(lease.OverlapAny(t.Paths, heldPaths)) > 0 {
			continue
		}
		wctx, cancel := context.WithTimeout(ctx, startHoldIO)
		ok, err := r.StartHolds.SaveStartHold(wctx, repo, StartHold{Start: startID, Task: t.Ref, Until: until}, now)
		cancel()
		if err != nil {
			return "", err
		}
		if ok {
			return t.Ref, nil
		}
		// Another copy held it, or this start, since the read: the next.
		taken[t.Ref] = true
	}
	return "", nil
}

// startHolds is what next_task read of the live start holds: the start
// asking (own, "" for an agent that isn't a start), the task held for it
// (ownTask) and the tasks held for other starts.
type startHolds struct {
	own, ownTask string
	others       map[string]bool
}

// startHoldsKey carries a next_task's *startHolds through ctx to nextOn.
type startHoldsKey struct{}

// readStartHolds reads repo's live start holds for agent's next_task: nil,
// nil when this server keeps none. An error when they can't be read: the
// caller hands nothing out (fail closed), since a task held for a start on
// its way could otherwise go to another agent.
func (r *Router) readStartHolds(ctx context.Context, repo, agent string) (*startHolds, error) {
	if r.StartHolds == nil {
		return nil, nil
	}
	rctx, cancel := context.WithTimeout(ctx, startHoldIO)
	live, err := r.StartHolds.StartHolds(rctx, repo, r.now())
	cancel()
	if err != nil {
		return nil, err
	}
	sh := &startHolds{}
	if _, id, ok := launcher.StartIDFromAgent(agent); ok {
		sh.own = id
	}
	for _, h := range live {
		if sh.own != "" && h.Start == sh.own {
			sh.ownTask = h.Task
			continue
		}
		if sh.others == nil {
			sh.others = map[string]bool{}
		}
		sh.others[h.Task] = true
	}
	return sh, nil
}

// startHoldsUnread is next_task's answer when the start holds can't be
// read: nothing new is handed out until they are.
func startHoldsUnread() Result {
	return Result{Status: Wait, Reason: "Mergepace couldn't read which tasks are held for agents it just started, so no task is handed out. Try again in a minute."}
}

// markStartHolds returns tasks with the start holds of ctx marked (a copy
// when any is): the task held for the asking start (ownStart) and those
// held for other starts (otherStart), which pick passes over.
func markStartHolds(ctx context.Context, tasks []Task) []Task {
	sh, _ := ctx.Value(startHoldsKey{}).(*startHolds)
	if sh == nil || (sh.ownTask == "" && len(sh.others) == 0) {
		return tasks
	}
	var out []Task
	for i, t := range tasks {
		own, other := t.Ref == sh.ownTask, sh.others[t.Ref]
		if !own && !other {
			continue
		}
		if out == nil {
			out = make([]Task, len(tasks))
			copy(out, tasks)
		}
		out[i].ownStart, out[i].otherStart = own, other
	}
	if out == nil {
		return tasks
	}
	return out
}

// ownHeldFirst is tasks with the one held for the asking start moved to the
// front (a copy when it moves), so it is tried first; every check still
// applies to it.
func ownHeldFirst(tasks []Task) []Task {
	for i, t := range tasks {
		if !t.ownStart {
			continue
		}
		if i == 0 {
			return tasks
		}
		out := make([]Task, 0, len(tasks))
		out = append(out, t)
		out = append(out, tasks[:i]...)
		return append(out, tasks[i+1:]...)
	}
	return tasks
}

// endStartHold ends the asking start's hold after its next_task, and tells
// the run when its held task wasn't the one handed out, and why (from the
// answer's skips; a task no longer in the list was closed, relabelled or
// claimed). A failure to end it is logged: the hold ends with its window.
func (r *Router) endStartHold(ctx context.Context, repo string, sh *startHolds, res Result) Result {
	if sh == nil || sh.own == "" || sh.ownTask == "" {
		return res
	}
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), startHoldIO)
	err := r.StartHolds.EndStartHold(wctx, repo, sh.own)
	cancel()
	if err != nil {
		r.logger().Warn("route: couldn't end a start's hold; it ends with its window", "repo", repo, "start", sh.own, "err", err)
	}
	if res.Task != nil && res.Task.Ref == sh.ownTask {
		return res
	}
	res.Reason = heldNotGiven(sh.ownTask, res.Skipped) + " " + res.Reason
	return res
}

// heldNotGiven says why task, held for the run's start, wasn't handed out.
func heldNotGiven(task string, skipped []Skip) string {
	for _, s := range skipped {
		if s.Task == task && s.With != "" {
			return "The task held for this run, " + task + ", can't be handed out now: " + strings.TrimSuffix(s.With, ".") + "."
		}
	}
	return "The task held for this run, " + task + ", is no longer free (closed, relabelled or claimed)."
}

// startHeldBusy is the files of the tasks in tasks held for other starts:
// busy for this next_task, as a claim's are, so a task sharing a file with
// one isn't handed out ahead of the run it is held for.
func startHeldBusy(tasks []Task) []InFlight {
	var out []InFlight
	for _, t := range tasks {
		if t.otherStart && len(t.Paths) > 0 {
			out = append(out, InFlight{Source: "the task " + t.Ref + ", held for a run Mergepace just started", Paths: t.Paths, holds: t.Ref})
		}
	}
	return out
}
