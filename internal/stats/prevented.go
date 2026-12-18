package stats

// "What Mergepace prevented" (issue #3019, for the Report's Usage section):
// plain counts of the waste Mergepace avoided, from events
// already recorded. Counts only: never a token or dollar figure, because
// what would have been spent without Mergepace can't be known honestly.

import (
	"strings"
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

// Codes read from events' Detail (the events' own docs say where they are
// recorded).
const (
	askedFilesInUse = "files_in_use"  // task_asked: the answer was files_in_use
	heldRunLimit    = "run_limit"     // task_held: the run reached its limit
	heldReviewRound = "review_rounds" // task_held: the task was set aside
)

// Prevented is what Mergepace prevented in a period. Every field is a count.
type Prevented struct {
	// StartsHeld counts starts held back, by reason (the start_held code:
	// budget, hourly_limit, paused, main_broken, no_launcher).
	StartsHeld map[string]int
	// FileClashes counts the times an agent's request for work was
	// answered files_in_use: it was routed around a file clash instead of
	// two agents changing the same files. It counts recorded answers: a
	// repeat of the same answer to the same agent within 10 minutes is
	// not recorded, so it is not a count of every clash.
	FileClashes int
	// StartsEmpty counts the launcher starts whose first next_task found no
	// task (start_empty, once per start). Wasted work shows it; it isn't
	// part of Total, since Mergepace didn't prevent these.
	StartsEmpty int
	// RunsStopped counts the times a run was stopped by its limit
	// (run_limit), once per task and agent.
	RunsStopped int
	// SelfHealed counts the times the watchdog fixed a stall by itself
	// (watchdog_healed, #3952), by invariant (the event's Detail: idle_team,
	// approved_not_merged, merge_stop_stale). It isn't part of Total: it is
	// not a start or a clash avoided.
	SelfHealed map[string]int
	// TasksSetAside counts tasks set aside after too many review rounds
	// (each task once). Nothing records review_rounds yet, so this reads
	// 0 until it does: the Report should not show a 0 as a fact.
	TasksSetAside int
}

// Total is the sum of all the counts.
func (p Prevented) Total() int {
	n := p.FileClashes + p.RunsStopped + p.TasksSetAside
	for _, c := range p.StartsHeld {
		n += c
	}
	return n
}

// PreventedKinds are the event kinds the counts read: a store counting
// in its database reads only these.
var PreventedKinds = []string{events.StartHeld, events.TaskAsked, events.TaskHeld, events.StartEmpty, events.WatchdogHealed}

// PreventedGroup is one group of a grouped count of a period's events of
// one repository: the events of one kind with one detail (trimmed, lower
// case), how many there are, and how many different tasks (not empty)
// they name.
type PreventedGroup struct {
	Kind   string
	Detail string
	Events int
	Tasks  int
}

// CountPrevented counts what Mergepace prevented in evs for the events from
// from up to (not including) to. Events of other kinds are ignored. A zero
// from or to leaves that side open. evs may hold several repositories; pass
// one repository's events for its numbers.
func CountPrevented(evs []Event, from, to time.Time) Prevented {
	type key struct{ kind, detail string }
	groups := map[key]*PreventedGroup{}
	var order []key
	tasks := map[key]map[string]bool{}
	for _, e := range evs {
		if (!from.IsZero() && e.At.Before(from)) || (!to.IsZero() && !e.At.Before(to)) {
			continue
		}
		k := key{e.Kind, preventedDetail(e.Detail)}
		g := groups[k]
		if g == nil {
			g = &PreventedGroup{Kind: k.kind, Detail: k.detail}
			groups[k], tasks[k] = g, map[string]bool{}
			order = append(order, k)
		}
		g.Events++
		if e.Task != "" {
			// The same task in two repositories is two tasks.
			tasks[k][strings.ToLower(e.Repo)+"|"+e.Task] = true
		}
	}
	list := make([]PreventedGroup, 0, len(order))
	for _, k := range order {
		g := *groups[k]
		g.Tasks = len(tasks[k])
		list = append(list, g)
	}
	return PreventedOf(list)
}

// PreventedOf counts what Mergepace prevented from a grouped count of one
// repository's events in a period (each kind and detail once). Groups of
// other kinds or details are ignored.
func PreventedOf(groups []PreventedGroup) Prevented {
	p := Prevented{StartsHeld: map[string]int{}}
	for _, g := range groups {
		detail := preventedDetail(g.Detail)
		switch g.Kind {
		case events.StartHeld:
			if detail != "" {
				p.StartsHeld[detail] += g.Events
			}
		case events.StartEmpty:
			p.StartsEmpty += g.Events
		case events.WatchdogHealed:
			if detail != "" {
				if p.SelfHealed == nil {
					p.SelfHealed = map[string]int{}
				}
				p.SelfHealed[detail] += g.Events
			}
		case events.TaskAsked:
			if detail == askedFilesInUse {
				p.FileClashes += g.Events
			}
		case events.TaskHeld:
			switch detail {
			case heldRunLimit:
				p.RunsStopped += g.Events
			case heldReviewRound:
				p.TasksSetAside += g.Tasks
			}
		}
	}
	return p
}

// preventedDetail is an event's detail as the counts compare it.
func preventedDetail(d string) string {
	return strings.ToLower(strings.TrimSpace(d))
}

// SelfHealedTotal is how many self-heals the watchdog made in all.
func (p Prevented) SelfHealedTotal() int {
	n := 0
	for _, c := range p.SelfHealed {
		n += c
	}
	return n
}
