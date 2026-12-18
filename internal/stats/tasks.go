package stats

import (
	"sort"
	"strings"
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

// Outcomes of a task round (design, "What is stored for the numbers",
// stats_tasks).
const (
	TaskPR        = "pr"         // a pull request was opened for it
	TaskGivenBack = "given_back" // the agent gave the claim back, no pull request
	TaskRanOut    = "ran_out"    // the claim expired, no pull request
	TaskOpen      = "open"       // not ended: waiting, or a claim is held
)

// TaskRound is one task's row for one pull request: what stats_tasks holds.
// Round 1 is the task up to its first pull request ending, round 2 what
// came after a redo, and so on. A task with no pull request has one round;
// so does one given back and not taken again.
type TaskRound struct {
	Repo  string
	Task  string
	Round int
	// Seen is the first task_seen, FirstHeld the first task_held, Taken the
	// first claim_granted of the round; zero when there was none.
	Seen, FirstHeld, Taken time.Time
	PR                     int       // the round's pull request, 0 for none
	Ended                  time.Time // its pull request merged or closed, or the last claim ended; zero while not ended
	// Outcome is TaskPR for a round with a pull request (whether or not it
	// is still open: the task itself got one), else TaskGivenBack or
	// TaskRanOut by how the last claim ended, else TaskOpen.
	Outcome string
	// Agent and FreeTask are the seconds the task spent in those parts (the
	// same rules as Timeline), up to Ended, or to now while not ended.
	Agent, FreeTask float64
	// Blockers are what task_held named, as written ("files #12", "after
	// #44"), in the order first seen.
	Blockers []string
}

// PersonPR says whether e, a pull request event (pr_opened, pr_merged …),
// is marked a person's pull request: its Detail is "person <branch>". Every
// other one counts as an agent's: those marked "agent <branch>", those
// recorded with no mark while the repository's lists couldn't be read
// (Detail is the branch alone), and older ones with another Detail. That
// is the stricter side for the merge brake, which counts such a merge as an
// agent's (fail closed); the stats count them the same way, so both read
// the mark through here.
func PersonPR(e events.Event) bool {
	return strings.HasPrefix(e.Detail, "person ")
}

// isAgentPROpened: e is a pr_opened for an agent's pull request. People's
// pull requests (PersonPR) are left out.
func isAgentPROpened(e Event) bool {
	return e.Kind == events.PROpened && !PersonPR(e.Event)
}

// isTakeoverGrant: the claim_granted took over another session's claim.
func isTakeoverGrant(e Event) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(e.Detail)), "from ")
}

// isTakeoverRelease: the claim_released was a takeover by the same owner.
func isTakeoverRelease(e Event) bool {
	return e.Kind == events.ClaimReleased && strings.HasPrefix(strings.ToLower(strings.TrimSpace(e.Detail)), "takeover")
}

// Tasks makes one TaskRound per task and pull request found in evs, as of
// now. A task is any name events carry in Task; a pull request counts for a
// task by its pr_opened (people's pull requests are left out, as in
// Timeline). Events after now are ignored. The result is sorted by
// repository (ignoring case), task, then round.
func Tasks(evs []Event, now time.Time) []TaskRound {
	list := sortedUpTo(evs, now)
	ix := newIndex(list)
	keys := make([]taskKey, 0, len(ix.byTask))
	for k := range ix.byTask {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].repo != keys[j].repo {
			return keys[i].repo < keys[j].repo
		}
		return keys[i].task < keys[j].task
	})
	var out []TaskRound
	for _, k := range keys {
		out = append(out, ix.rounds(k, now)...)
	}
	return out
}

// prSpan is a task's pull request: where it opened and where it ended in
// the sorted events (-1 while open).
type prSpan struct {
	pr        int
	open, end int
}

// spans lists the agent pull requests of the task whose event positions
// are idx, in the order they opened.
func (ix *index) spans(idx []int) []prSpan {
	var out []prSpan
	for _, j := range idx {
		e := ix.evs[j]
		if !isAgentPROpened(e) || e.PR == 0 || ix.opened[pullOf(e)] != j {
			continue
		}
		s := prSpan{pr: e.PR, open: j, end: -1}
		for _, q := range ix.byPull[pullOf(e)] {
			if q <= j {
				continue
			}
			k := ix.evs[q].Kind
			if k == events.PRMerged || k == events.PRClosed {
				s.end = q
			} else if k == events.PRReopened {
				s.end = -1
			}
			if k == events.PRMerged {
				break
			}
		}
		out = append(out, s)
	}
	return out
}

// rounds makes the rounds of one task.
func (ix *index) rounds(k taskKey, now time.Time) []TaskRound {
	idx := ix.byTask[k]
	spans := ix.spans(idx)
	var out []TaskRound
	from := 0 // first position (in idx terms: any event position >= from) of the round
	for n, s := range spans {
		to := len(ix.evs) // last position of the round, inclusive
		if s.end >= 0 {
			to = s.end
		}
		if n+1 < len(spans) && spans[n+1].open-1 < to {
			to = spans[n+1].open - 1
		}
		r := ix.round(idx, from, to)
		r.Round, r.PR, r.Outcome = n+1, s.pr, TaskPR
		r.Repo, r.Task = ix.evs[s.open].Repo, ix.evs[s.open].Task
		endAt := now
		if s.end >= 0 {
			r.Ended = ix.evs[s.end].At
			endAt = r.Ended
		}
		r.Agent, r.FreeTask = ix.waits(ix.evs[s.open], s.open, endAt)
		out = append(out, r)
		from = to + 1
	}
	// Events after the last pull request ended (or all, with none): a round
	// with no pull request, if the task was seen, held or taken in it.
	r := ix.round(idx, from, len(ix.evs))
	if r.Seen.IsZero() && r.FirstHeld.IsZero() && r.Taken.IsZero() {
		return out
	}
	first := ix.evs[idx[0]]
	for _, j := range idx {
		if j >= from {
			first = ix.evs[j]
			break
		}
	}
	r.Round, r.Repo, r.Task = len(out)+1, first.Repo, first.Task
	held, endKind := false, ""
	for _, j := range idx {
		if j < from {
			continue
		}
		switch e := ix.evs[j]; e.Kind {
		case events.ClaimGranted:
			held = true
		case events.ClaimReleased, events.ClaimExpired:
			held = false
			if !isTakeoverRelease(e) {
				endKind, r.Ended = e.Kind, e.At
			}
		case events.ClaimDone:
			held = false
		}
	}
	r.Outcome = TaskOpen
	if held {
		r.Ended = time.Time{}
	} else if endKind == events.ClaimReleased {
		r.Outcome = TaskGivenBack
	} else if endKind == events.ClaimExpired {
		r.Outcome = TaskRanOut
	}
	endAt := now
	if r.Outcome != TaskOpen {
		endAt = r.Ended
	}
	r.Agent, r.FreeTask = ix.waits(Event{Event: events.Event{Repo: r.Repo, Task: r.Task}}, len(ix.evs), endAt)
	return append(out, r)
}

// round reads the task events (positions idx) from position from to to
// (inclusive).
func (ix *index) round(idx []int, from, to int) TaskRound {
	var r TaskRound
	seen := map[string]bool{}
	for _, j := range idx {
		if j < from || j > to {
			continue
		}
		e := ix.evs[j]
		switch e.Kind {
		case TaskSeen:
			if r.Seen.IsZero() {
				r.Seen = e.At
			}
		case TaskHeld:
			if r.FirstHeld.IsZero() {
				r.FirstHeld = e.At
			}
			if bl, ok := parseHeld(e); ok && !seen[e.Detail] {
				seen[e.Detail] = true
				r.Blockers = append(r.Blockers, bl.kind+" "+bl.ref)
			}
		case events.ClaimGranted:
			if r.Taken.IsZero() {
				r.Taken = e.At
			}
		}
	}
	return r
}

// waits is the seconds the task of op spent in agent and free_task before
// position i (a pull request opening, or the end of the events), cut off at
// endAt. The parts are Timeline's.
func (ix *index) waits(op Event, i int, endAt time.Time) (agent, free float64) {
	var b builder
	ix.beforePull(&b, op, i)
	b.end(endAt)
	for _, p := range b.parts {
		end := p.End
		if end.After(endAt) {
			end = endAt
		}
		sec := max(end.Sub(p.Start), 0).Seconds()
		switch p.Name {
		case PartAgent:
			agent += sec
		case PartFreeTask:
			free += sec
		}
	}
	return agent, free
}

// AddTaskCounts adds to days (from Daily) the task counts, and returns the
// days sorted like Daily's, with new days for counts on days that had no
// parts:
//   - TasksTaken on the day of each claim_granted, not counting takeovers
//     (Detail "from …");
//   - TasksGivenBack and TasksRanOut on the day a claim_released or
//     claim_expired ended a claim with no agent pr_opened naming the task
//     (see handedOff: in the claim, within an hour after it, or already open
//     when it began; a person's pull request, Detail "person …", doesn't
//     count, as in Tasks). A claim_released with Detail
//     "takeover" is neither. A claim_released or claim_expired whose
//     claim_granted isn't in evs (trimmed from the events kept) isn't
//     counted.
//
// Events after now are ignored.
func AddTaskCounts(days []Day, evs []Event, now time.Time) []Day {
	ix := newIndex(sortedUpTo(evs, now))
	get := dayGetter(&days)
	for _, idx := range ix.byTask {
		grant := -1
		for _, j := range idx {
			e := ix.evs[j]
			switch e.Kind {
			case events.ClaimGranted:
				if !isTakeoverGrant(e) {
					get(e.Repo, e.At).TasksTaken++
				}
				grant = j
			case events.ClaimReleased, events.ClaimExpired:
				if grant >= 0 && !isTakeoverRelease(e) && !ix.handedOff(idx, grant, j) {
					if e.Kind == events.ClaimReleased {
						get(e.Repo, e.At).TasksGivenBack++
					} else {
						get(e.Repo, e.At).TasksRanOut++
					}
				}
				grant = -1
			case events.ClaimDone:
				grant = -1
			}
		}
	}
	sortDays(days)
	return days
}

// handoffWindow is how long after a claim ends an agent pull request naming
// its task still shows the claim was a finished hand-off (the webhook can
// arrive after the claim is given back).
const handoffWindow = time.Hour

// handedOff says whether the claim from position a (its claim_granted) to b
// (its claim_released or claim_expired) ended with a pull request, among the
// task events idx: an agent pr_opened (isAgentPROpened) naming the task
//   - between a and b, or
//   - up to handoffWindow after b, or
//   - before a, on a pull request not merged or closed before a (the claim
//     pushed to a pull request already open).
func (ix *index) handedOff(idx []int, a, b int) bool {
	grant, end := ix.evs[a].At, ix.evs[b].At
	for _, j := range idx {
		e := ix.evs[j]
		if !isAgentPROpened(e) {
			continue
		}
		switch {
		case j > a && j < b:
			return true
		case j >= b && !e.At.After(end.Add(handoffWindow)):
			return true
		case j < a && !ix.endedBefore(e, grant):
			return true
		}
	}
	return false
}

// endedBefore says whether the pull request of e was merged or closed before at.
func (ix *index) endedBefore(e Event, at time.Time) bool {
	for _, j := range ix.byPull[pullOf(e)] {
		x := ix.evs[j]
		if !x.At.Before(at) {
			break
		}
		switch x.Kind {
		case events.PRMerged, events.PRClosed:
			return true
		case events.PRReopened:
			return false
		}
	}
	return false
}

// BlockerDay is what waited on one blocker in one repository on one UTC
// day: stats_blockers.
type BlockerDay struct {
	Repo string
	Date time.Time // the day's start, 00:00 UTC
	// Kind is "files" (Ref is a pull request changing the task's files) or
	// "after" (Ref is a task it waits for); Ref is lower case.
	Kind, Ref string
	// Tasks is how many waits began on this day, Seconds the time waited on
	// this day (a wait over midnight is split).
	Tasks   int
	Seconds float64
}

type blockerKey struct {
	repo string
	date time.Time
	bl   blocker
}

// Blockers adds up, per repository, day and blocker, the tasks that waited
// on it (from their task_held Details) and for how long. A wait runs from
// the task_held to the first of: the blocker done (a pull request merged or
// closed, a task done), the task's next claim_granted, and now. A task_held
// repeated while the wait lasts adds nothing. The result is sorted by
// repository (ignoring case), day, kind, then blocker.
func Blockers(evs []Event, now time.Time) []BlockerDay {
	ix := newIndex(sortedUpTo(evs, now))
	rows := map[blockerKey]*BlockerDay{}
	names := map[string]string{}
	get := func(repo string, at time.Time, bl blocker) *BlockerDay {
		low := strings.ToLower(repo)
		if _, ok := names[low]; !ok {
			names[low] = repo
		}
		k := blockerKey{low, dayOf(at), bl}
		r := rows[k]
		if r == nil {
			r = &BlockerDay{Repo: names[low], Date: k.date, Kind: bl.kind, Ref: bl.ref}
			rows[k] = r
		}
		return r
	}
	for _, idx := range ix.byTask {
		waitEnds := map[blocker]time.Time{}
		for p, j := range idx {
			e := ix.evs[j]
			if e.Kind != TaskHeld {
				continue
			}
			bl, ok := parseHeld(e)
			if !ok {
				continue
			}
			bl.ref = strings.TrimPrefix(bl.ref, "pr ")
			if end, ok := waitEnds[bl]; ok && e.At.Before(end) {
				continue // the same wait, noted again
			}
			end := now
			if d := ix.done(blocker{bl.kind, bl.ref}, e.Repo, j); d >= 0 {
				end = ix.evs[d].At
			}
			for _, q := range idx[p+1:] {
				if ix.evs[q].Kind == events.ClaimGranted {
					if at := ix.evs[q].At; at.Before(end) {
						end = at
					}
					break
				}
			}
			waitEnds[bl] = end
			if !end.After(e.At) {
				continue
			}
			get(e.Repo, e.At, bl).Tasks++
			for from := e.At; from.Before(end); {
				to := dayOf(from).Add(24 * time.Hour)
				if end.Before(to) {
					to = end
				}
				get(e.Repo, from, bl).Seconds += to.Sub(from).Seconds()
				from = to
			}
		}
	}
	out := make([]BlockerDay, 0, len(rows))
	for _, r := range rows {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if x, y := strings.ToLower(a.Repo), strings.ToLower(b.Repo); x != y {
			return x < y
		}
		if !a.Date.Equal(b.Date) {
			return a.Date.Before(b.Date)
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Ref < b.Ref
	})
	return out
}
