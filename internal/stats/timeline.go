// Package stats turns a repository's events into numbers: where each agent
// pull request's time goes, and later the daily sums, per-agent numbers and
// suggestions (docs/design/stats/README.md).
//
// Everything here is pure: no database, no code host, no clock reads. The
// caller passes the events and the time the numbers are computed at.
package stats

import (
	"strconv"
	"strings"
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

// Kinds of events that internal/events doesn't record yet (design, "What is
// recorded"). They are read here so the split is ready when they arrive.
const (
	PRPushed = "pr_pushed" // PR; Detail: the new head commit (12 characters)
	PRPhase  = "pr_phase"  // PR; Detail: "<phase> <head12> <line number> <line kind>"
	TaskSeen = "task_seen" // Task: first in a ready list (once per task until it's taken)
	TaskHeld = "task_held" // Task; Detail: "files <blocker>" or "after <blocker>"
)

// Phases: the first word of a pr_phase Detail (design, "The phase of an
// open pull request").
const (
	PhaseDraft        = "draft"
	PhaseTests        = "tests"
	PhaseNoTests      = "no_tests"
	PhaseTestsFailed  = "tests_failed"
	PhaseChangesAsked = "changes_asked"
	PhaseReady        = "ready"
	PhaseReviewAgent  = "review_agent"
	PhaseReviewPeople = "review_people"
	PhaseHeld         = "held"
)

// Parts of a pull request's life (design, "Parts").
const (
	PartAgent        = "agent"         // waiting for an agent
	PartFreeTask     = "free_task"     // waiting for a free task
	PartWorking      = "working"       // agent working (not waiting)
	PartTests        = "tests"         // waiting for tests
	PartFixTests     = "fix_tests"     // fixing failed tests
	PartFixReview    = "fix_review"    // fixing after changes were asked
	PartReviewAgent  = "review_agent"  // waiting for the reviewer agent
	PartReviewPeople = "review_people" // waiting for people to approve
	PartMerge        = "merge"         // approved, waiting to be merged
	PartHeld         = "held"          // held by the rules
	PartUnknown      = "unknown"       // not known: no phase was ever recorded
)

// Outcomes of a pull request: what happened last.
const (
	OutcomeMerged = "merged"
	OutcomeClosed = "closed"
	OutcomeOpen   = "open"
)

// partOf maps a phase to its part. Phases not listed are ignored.
var partOf = map[string]string{
	PhaseDraft:        PartWorking,
	PhaseTests:        PartTests,
	PhaseNoTests:      PartHeld,
	PhaseTestsFailed:  PartFixTests,
	PhaseChangesAsked: PartFixReview,
	PhaseReady:        PartMerge,
	PhaseReviewAgent:  PartReviewAgent,
	PhaseReviewPeople: PartReviewPeople,
	PhaseHeld:         PartHeld,
}

// Event is a recorded event with its database ID, which orders events saved
// at the same time.
type Event struct {
	events.Event
	ID int64
}

// Part is one stretch of a pull request's life.
type Part struct {
	Name       string
	Start, End time.Time
	// Line is the kind of merge rules line that decided the pr_phase that
	// started the part (the fourth word of its Detail: default, risky,
	// alert, tests or other), "" for a part no pr_phase started. A repeated
	// pr_phase with the same phase continues the part and keeps its line.
	Line string
}

// Duration is how long the part lasted.
func (p Part) Duration() time.Duration { return p.End.Sub(p.Start) }

// PullParts is one agent pull request's life split into parts. The parts
// are in order, never overlap and leave no gap, except while the pull
// request was closed (from pr_closed to pr_reopened).
type PullParts struct {
	Repo     string
	PR       int
	Task     string // the task its text names; "" when none
	Outcome  string // OutcomeMerged, OutcomeClosed or OutcomeOpen
	Reopened bool
	Parts    []Part
}

// Timeline splits each agent pull request found in evs into parts, as of
// now. A pull request is found by its pr_opened event; people's pull
// requests (PersonPR) are left out. Events
// after now are ignored. The result is in the order the pull requests
// opened. Events at the same time keep the order they were saved in (by
// ID).
func Timeline(evs []Event, now time.Time) []PullParts {
	list := sortedUpTo(evs, now)
	ix := newIndex(list)
	var out []PullParts
	for i, e := range list {
		if e.Kind != events.PROpened || e.PR == 0 || ix.opened[pullOf(e)] != i {
			continue // not a pull request opening, or a repeat of one
		}
		if PersonPR(e.Event) {
			continue
		}
		out = append(out, ix.pull(i, now))
	}
	return out
}

type pullKey struct {
	repo string
	pr   int
}

type taskKey struct {
	repo, task string
}

func pullOf(e Event) pullKey { return pullKey{strings.ToLower(e.Repo), e.PR} }

func taskOf(repo, task string) taskKey {
	return taskKey{strings.ToLower(repo), strings.ToLower(task)}
}

// index holds the sorted events and, for each pull request and task, the
// positions of its events in order, so each pull request reads only its
// own events.
type index struct {
	evs    []Event
	opened map[pullKey]int // first pr_opened
	byPull map[pullKey][]int
	byTask map[taskKey][]int
}

func newIndex(evs []Event) *index {
	ix := &index{evs: evs, opened: map[pullKey]int{}, byPull: map[pullKey][]int{}, byTask: map[taskKey][]int{}}
	for i, e := range evs {
		if e.PR != 0 {
			k := pullOf(e)
			ix.byPull[k] = append(ix.byPull[k], i)
			if _, ok := ix.opened[k]; !ok && e.Kind == events.PROpened {
				ix.opened[k] = i
			}
		}
		if e.Task != "" {
			k := taskOf(e.Repo, e.Task)
			ix.byTask[k] = append(ix.byTask[k], i)
		}
	}
	return ix
}

// builder collects parts as the current one changes.
type builder struct {
	parts []Part
	cur   string // "" when in no part (before the start, or closed)
	line  string // the current part's Line
	since time.Time
}

// start ends the current part at at and starts name there, even if it has
// the same name.
func (b *builder) start(name string, at time.Time) {
	b.end(at)
	b.cur, b.since = name, at
}

// moveLine is move for a part a pr_phase decided by a line of kind line
// starts.
func (b *builder) moveLine(name, line string, at time.Time) {
	if name != b.cur {
		b.start(name, at)
		b.line = line
	}
}

// move starts name at at unless the current part already is name.
func (b *builder) move(name string, at time.Time) {
	if name != b.cur {
		b.start(name, at)
	}
}

// end closes the current part at at. A part of no length is dropped.
func (b *builder) end(at time.Time) {
	if b.cur != "" && at.After(b.since) {
		b.parts = append(b.parts, Part{Name: b.cur, Start: b.since, End: at, Line: b.line})
	}
	b.cur, b.line = "", ""
}

// pull splits the life of the pull request opened at position i.
func (ix *index) pull(i int, now time.Time) PullParts {
	op := ix.evs[i]
	p := PullParts{Repo: op.Repo, PR: op.PR, Task: op.Task, Outcome: OutcomeOpen}
	var b builder
	if op.Task != "" {
		ix.beforePull(&b, op, i)
	}
	ix.afterPull(&b, &p, i)
	if p.Outcome == OutcomeOpen {
		b.end(now)
	}
	p.Parts = b.parts
	return p
}

// beforePull adds the parts from the task's start to pr_opened (position
// i): agent, free_task and working. Only events before pr_opened are read,
// so these parts end there at the latest.
func (ix *index) beforePull(b *builder, op Event, i int) {
	tk := taskOf(op.Repo, op.Task)
	idx := ix.byTask[tk]
	// The task's start: the end of an earlier pull request for the same
	// task (that time was counted for it), else its first task_seen, else
	// its first claim (the task was chosen without being listed).
	from, state := -1, ""
	for _, j := range idx {
		if j >= i {
			break
		}
		if e := ix.evs[j]; (e.Kind == events.PRClosed || e.Kind == events.PRMerged) && e.PR != op.PR {
			from, state = j, PartAgent
		}
	}
	if from >= 0 && ix.claimHeld(idx, from) {
		state = PartWorking
	}
	for _, kind := range []string{TaskSeen, events.ClaimGranted} {
		for _, j := range idx {
			if from >= 0 || j >= i {
				break
			}
			if ix.evs[j].Kind == kind {
				from, state = j, PartAgent
				if kind == events.ClaimGranted {
					state = PartWorking
				}
			}
		}
	}
	if from < 0 {
		return // the timeline starts at pr_opened
	}
	b.start(state, ix.evs[from].At)
	blockers := map[blocker]int{} // → position of its task_held
	for _, j := range idx {
		if j <= from {
			continue
		}
		if j >= i {
			break
		}
		ix.freeIfDone(b, blockers, op.Repo, j)
		e := ix.evs[j]
		switch e.Kind {
		case events.ClaimGranted:
			b.move(PartWorking, e.At)
			clear(blockers)
		case events.ClaimReleased, events.ClaimExpired:
			if b.cur == PartWorking {
				b.move(PartAgent, e.At)
			}
		case TaskHeld:
			if bl, ok := parseHeld(e); ok && (b.cur == PartAgent || b.cur == PartFreeTask) {
				blockers[bl] = j
				b.move(PartFreeTask, e.At)
			}
		}
	}
	ix.freeIfDone(b, blockers, op.Repo, i)
}

// claimHeld says whether a claim on the task was held just before position
// before. idx is the task's event positions.
func (ix *index) claimHeld(idx []int, before int) bool {
	held := false
	for _, j := range idx {
		if j >= before {
			break
		}
		switch ix.evs[j].Kind {
		case events.ClaimGranted:
			held = true
		case events.ClaimReleased, events.ClaimExpired, events.ClaimDone:
			held = false
		}
	}
	return held
}

// blocker is what a task_held names: a pull request changing the task's
// files ("files #12", or "one_at_a_time <file>" with the pull request in the event), or a task it waits for ("after #44").
type blocker struct {
	kind, ref string
}

func parseHeld(e Event) (blocker, bool) {
	kind, ref, _ := strings.Cut(strings.TrimSpace(e.Detail), " ")
	ref = strings.ToLower(strings.TrimSpace(ref))
	if kind == "one_at_a_time" {
		// Held for a file under routing.one_at_a_time: the event's pull
		// request is the one changing it, so it waits like "files #12".
		// An older event without it can't be told apart: not a wait.
		if e.PR <= 0 {
			return blocker{}, false
		}
		return blocker{"files", "#" + strconv.Itoa(e.PR)}, true
	}
	if (kind != "files" && kind != "after") || ref == "" {
		return blocker{}, false
	}
	return blocker{kind, ref}, true
}

// freeIfDone moves from free_task to agent when every blocker was done
// before position j, at the time the last one was done.
func (ix *index) freeIfDone(b *builder, blockers map[blocker]int, repo string, j int) {
	if b.cur != PartFreeTask || len(blockers) == 0 {
		return
	}
	last := -1
	for bl, held := range blockers {
		d := ix.done(bl, repo, held)
		if d < 0 || d >= j {
			return
		}
		last = max(last, d)
	}
	b.move(PartAgent, ix.evs[last].At)
	clear(blockers)
}

// done returns the position of the first event after position after that
// ends bl: its pull request merging or closing ("files"), or its task done
// ("after"); -1 if none.
func (ix *index) done(bl blocker, repo string, after int) int {
	var idx []int
	if bl.kind == "files" {
		n, err := strconv.Atoi(strings.TrimPrefix(strings.TrimPrefix(bl.ref, "pr "), "#"))
		if err != nil {
			return -1
		}
		idx = ix.byPull[pullKey{strings.ToLower(repo), n}]
	} else {
		idx = ix.byTask[taskOf(repo, bl.ref)]
	}
	for _, j := range idx {
		if j <= after {
			continue
		}
		switch k := ix.evs[j].Kind; {
		case bl.kind == "files" && (k == events.PRMerged || k == events.PRClosed),
			bl.kind == "after" && (k == events.ClaimDone || k == events.PRMerged):
			return j
		}
	}
	return -1
}

// afterPull adds the parts from pr_opened (position i) to the end. With no
// pr_phase for the pull request at all, its time after pr_opened is
// unknown.
func (ix *index) afterPull(b *builder, p *PullParts, i int) {
	idx := ix.byPull[pullOf(ix.evs[i])]
	known := false
	for _, j := range idx {
		if e := ix.evs[j]; j > i && e.Kind == PRPhase && partOf[phase(e.Detail)] != "" {
			known = true
			break
		}
	}
	first := PartUnknown
	if known {
		first = PartTests
	}
	b.start(first, ix.evs[i].At)
	open := true
	for _, j := range idx {
		if j <= i {
			continue
		}
		e := ix.evs[j]
		switch e.Kind {
		case events.PRMerged:
			if open {
				b.end(e.At)
				p.Outcome = OutcomeMerged
				return
			}
		case events.PRClosed:
			if open {
				b.end(e.At)
				open, p.Outcome = false, OutcomeClosed
			}
		case events.PRReopened:
			if !open {
				b.start(first, e.At)
				open, p.Outcome, p.Reopened = true, OutcomeOpen, true
			}
		case PRPushed:
			if open && known {
				b.start(PartTests, e.At) // a new commit: waiting for its tests
			}
		case PRPhase:
			if name := partOf[phase(e.Detail)]; open && known && name != "" {
				b.moveLine(name, phaseLine(e.Detail), e.At)
			}
		}
	}
}

// phase is the first word of a pr_phase Detail.
func phase(detail string) string {
	f, _, _ := strings.Cut(strings.TrimSpace(detail), " ")
	return f
}

// phaseLine is the fourth word of a pr_phase Detail: the kind of merge rules
// line that decided ("default" for "Anything else"), or "" when missing.
func phaseLine(detail string) string {
	if f := strings.Fields(detail); len(f) >= 4 {
		return f[3]
	}
	return ""
}
