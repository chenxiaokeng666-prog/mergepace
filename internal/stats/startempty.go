package stats

import (
	"sort"

	"github.com/mergepace/mergepace/internal/events"
)

// EmptyStarts counts the launcher starts whose next_task found no task,
// apart by what the start was for (#6453): a new_work start that found
// nothing is a wasted run; a merge, checks or fixer run that did its job
// and then asked for new work once more is one cheap call.
type EmptyStarts struct {
	// Total is every start_empty event; NewWork those of a new_work start;
	// Other those of any other rule; Unknown those with no rule saved
	// (older events).
	Total, NewWork, Other, Unknown int
	// TopWhy is the reason most of the new_work ones gave ("" when none
	// gave one); TopWhyCount how many.
	TopWhy      string
	TopWhyCount int
}

// EmptyStartsOf counts what groups hold of start_empty events, a grouped
// count of one repository's events (each kind and detail once).
func EmptyStartsOf(groups []PreventedGroup) EmptyStarts {
	var e EmptyStarts
	why := map[string]int{}
	for _, g := range groups {
		if g.Kind != events.StartEmpty {
			continue
		}
		e.Total += g.Events
		rule, w := events.StartEmptyRuleWhy(g.Detail)
		switch rule {
		case "":
			e.Unknown += g.Events
		case "new_work":
			e.NewWork += g.Events
			if w != "" {
				why[w] += g.Events
			}
		default:
			e.Other += g.Events
		}
	}
	reasons := make([]string, 0, len(why))
	for w := range why {
		reasons = append(reasons, w)
	}
	sort.Strings(reasons) // a tie goes to the first by name, so every copy says the same
	for _, w := range reasons {
		if why[w] > e.TopWhyCount {
			e.TopWhy, e.TopWhyCount = w, why[w]
		}
	}
	return e
}

// EmptyByReason counts empty starts by the rule that made the start
// ("new_work", "merge", …) and then by the reason next_task gave ("" when
// none was saved). Starts with no rule saved (older events) are left out.
type EmptyByReason map[string]map[string]int

// EmptyStartsByReason groups what a grouped count of start_empty events
// holds, for rule 27.
func EmptyStartsByReason(groups []PreventedGroup) EmptyByReason {
	out := EmptyByReason{}
	for _, g := range groups {
		if g.Kind != events.StartEmpty {
			continue
		}
		rule, why := events.StartEmptyRuleWhy(g.Detail)
		if rule == "" {
			continue
		}
		if out[rule] == nil {
			out[rule] = map[string]int{}
		}
		out[rule][why] += g.Events
	}
	return out
}
