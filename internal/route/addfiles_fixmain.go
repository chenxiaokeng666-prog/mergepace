package route

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/lease"
)

// The fix-main task's add_files (#6492). While main is red only the fix
// may merge, so an open pull request holding a file the fix needs can't
// merge before it anyway: refusing the file left main red with nobody able
// to finish the fix (13 Dec: a one-line change to a file another open pull
// request held). So for a claim on the fix-main task, an open pull request
// (not a live claim) doesn't hold files: the file is added, and the answer
// names that pull request (SharedWith), which will need main merged in
// once the fix lands (the conflict rule then starts its builder).
//
// A live claim still refuses the file, as for any task: two agents never
// change one file at once. The refusal is recorded on the fixer's start
// (StartClaim.HeldClaim, as Claim records its own refusals), so the
// dispatcher starts no fixer for that head while the claim lives and
// starts one again once it ends (dispatch's waitsForRefusal), instead of
// leaving the fix's pull request with nobody to finish it.
//
// Only the fix-main task gets this: Mergepace's own claim on FixMainRef,
// never a task a pull request or an issue names.

// fixMainWaitNote ends add_files' answer when a live claim holds a file
// the fix-main task needs.
const fixMainWaitNote = "Give your claim back (release_claim) and stop: a fixer is started again once that claim ends."

// splitOpenPulls is busy without the open pull requests, for a claim on
// task: only the fix-main task skips them (#6492); every other task gets
// busy as it is. pulls are the open pull requests left out.
func splitOpenPulls(task string, busy []InFlight) (held, pulls []InFlight) {
	if task != FixMainRef {
		return busy, nil
	}
	for _, f := range busy {
		if f.PR != 0 {
			pulls = append(pulls, f)
		} else {
			held = append(held, f)
		}
	}
	return held, pulls
}

// sharedWith are the numbers of the open pull requests in pulls that change
// one of added too, lowest first.
func sharedWith(added []string, pulls []InFlight) []int {
	var out []int
	for _, f := range pulls {
		if len(lease.OverlapAny(added, f.Paths)) > 0 && !slices.Contains(out, f.PR) {
			out = append(out, f.PR)
		}
	}
	slices.Sort(out)
	return out
}

// fixMainAddReason is addReason for the fix-main task: the files open pull
// requests share (shared) are named with what follows for them, and a file
// a live claim holds ends with fixMainWaitNote, not with an After: line
// (the fix-main task has no issue to put it on).
func fixMainAddReason(added []string, conflicts []Skip, question []string, shared []int) string {
	var parts []string
	if len(added) > 0 || (len(conflicts) == 0 && len(question) == 0) {
		parts = append(parts, addReason(added, nil, nil, nil))
	}
	if len(shared) > 0 {
		refs := make([]string, len(shared))
		for i, n := range shared {
			refs[i] = "#" + strconv.Itoa(n)
		}
		parts = append(parts, fmt.Sprintf("Open pull request %s changes them too: main is red, so only your fix merges, and %s will need main merged in after it.",
			strings.Join(refs, ", "), strings.Join(refs, ", ")))
	}
	if len(conflicts) > 0 {
		var with []string
		for _, s := range conflicts {
			with = append(with, strings.Join(s.Conflicts, ", ")+" ("+s.With+")")
		}
		parts = append(parts, "Not added, another agent's claim holds them: "+strings.Join(with, "; ")+". "+fixMainWaitNote)
	}
	if len(question) > 0 {
		parts = append(parts, addReason(nil, nil, question, nil))
	}
	return strings.Join(parts, " ")
}

// noteFixMainRefusal records on the start of l's run (its agent name ends
// with the start ID) that a live claim holds a file the fix-main task
// needs (conflicts, add_files' refusals), so the dispatcher waits for that
// claim before it starts another fixer, and starts one once it ends. It is
// recorded for the fix-main task and for the branch of each of the claim's
// own open pull requests (own, from ownPulls): the task a fixer started
// for that pull request carries. Nothing is recorded for another task,
// without NoteStartClaim, a start ID or a holder, or for a refusal that
// isn't another agent's claim.
func (r *Router) noteFixMainRefusal(ctx context.Context, l lease.Lease, own map[int]string, conflicts []Skip) {
	if r.NoteStartClaim == nil || l.Task != FixMainRef || len(conflicts) == 0 {
		return
	}
	holder := HolderFrom(ctx)
	if holder == "" {
		return
	}
	_, id, ok := launcher.StartIDFromAgent(l.Agent)
	if !ok {
		return
	}
	c, ok := startClaimOf(Result{Status: Conflict, Skipped: conflicts})
	if !ok || c.HeldClaim == "" {
		return
	}
	tasks := []string{l.Task}
	prs := make([]int, 0, len(own))
	for n := range own {
		prs = append(prs, n)
	}
	slices.Sort(prs)
	for _, n := range prs {
		if b := own[n]; b != "" && !slices.Contains(tasks, b) {
			tasks = append(tasks, b)
		}
	}
	for _, t := range tasks {
		r.NoteStartClaim(ctx, l.Repo, id, holder, t, c)
	}
}
