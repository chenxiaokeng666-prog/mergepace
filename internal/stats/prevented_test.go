package stats

import (
	"reflect"
	"slices"
	"testing"

	"github.com/mergepace/mergepace/internal/events"
)

func prevEv(m int, kind, task, detail string) Event {
	return Event{Event: events.Event{At: at(m), Repo: "acme/app", Kind: kind, Task: task, Detail: detail}}
}

func TestCountPrevented(t *testing.T) {
	t.Parallel()
	evs := []Event{
		prevEv(1, events.StartHeld, "", "budget"),
		prevEv(2, events.StartHeld, "", "budget"),
		prevEv(3, events.StartHeld, "#4", "paused"),
		prevEv(4, events.StartHeld, "", ""), // no reason: not counted
		prevEv(5, events.TaskAsked, "", "files_in_use"),
		prevEv(6, events.TaskAsked, "", "files_in_use"),
		prevEv(7, events.TaskAsked, "", "assigned"),
		prevEv(8, events.TaskHeld, "#4", "run_limit"),
		prevEv(9, events.TaskHeld, "#5", "run_limit"),
		prevEv(10, events.TaskHeld, "#6", "review_rounds"),
		prevEv(11, events.TaskHeld, "#6", "review_rounds"), // same task: once
		prevEv(12, events.TaskHeld, "#7", "files #12"),     // not counted here
		prevEv(13, events.PRPhase, "", "budget"),
	}
	got := CountPrevented(evs, at(0), at(100))
	want := Prevented{StartsHeld: map[string]int{"budget": 2, "paused": 1}, FileClashes: 2, RunsStopped: 2, TasksSetAside: 1}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if got.Total() != 8 {
		t.Fatalf("Total = %d, want 8", got.Total())
	}
}

func TestCountPreventedPeriod(t *testing.T) {
	t.Parallel()
	evs := []Event{
		prevEv(1, events.TaskAsked, "", "files_in_use"),
		prevEv(10, events.TaskAsked, "", "files_in_use"),
		prevEv(20, events.TaskAsked, "", "files_in_use"),
	}
	if got := CountPrevented(evs, at(10), at(20)); got.FileClashes != 1 {
		t.Fatalf("the period is from (included) to to (not included): got %d, want 1", got.FileClashes)
	}
	if got := CountPrevented(evs, at(0), at(0)); got.Total() != 0 {
		t.Fatalf("empty period: got %d", got.Total())
	}
	if got := CountPrevented(nil, at(0), at(5)); got.Total() != 0 || got.StartsHeld == nil {
		t.Fatalf("no events: %+v", got)
	}
}

// A grouped count gives the same numbers as counting the events one by
// one, so a store can count in its database.
func TestPreventedOfGroups(t *testing.T) {
	t.Parallel()
	got := PreventedOf([]PreventedGroup{
		{Kind: events.StartHeld, Detail: "budget", Events: 2},
		{Kind: events.StartHeld, Detail: " Paused ", Events: 1},
		{Kind: events.StartHeld, Detail: "", Events: 4}, // no reason: not counted
		{Kind: events.TaskAsked, Detail: "files_in_use", Events: 2},
		{Kind: events.TaskAsked, Detail: "assigned", Events: 9},
		{Kind: events.TaskHeld, Detail: "run_limit", Events: 2, Tasks: 2},
		{Kind: events.TaskHeld, Detail: "review_rounds", Events: 5, Tasks: 1}, // tasks, not events
		{Kind: events.TaskHeld, Detail: "files #12", Events: 3, Tasks: 1},
		{Kind: events.PRPhase, Detail: "budget", Events: 7},
		{Kind: events.StartEmpty, Detail: "light files", Events: 2},
		{Kind: events.StartEmpty, Detail: "- -", Events: 1},
		{Kind: events.StartEmpty, Detail: "light files 4:files:pr7,5:after:t3", Events: 3}, // newer format counts the same
	})
	want := Prevented{StartsHeld: map[string]int{"budget": 2, "paused": 1}, FileClashes: 2, RunsStopped: 2, TasksSetAside: 1, StartsEmpty: 6}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if got := PreventedOf(nil); got.Total() != 0 || got.StartsHeld == nil {
		t.Fatalf("no groups: %+v", got)
	}
}

// The watchdog's self-heals are counted by invariant (#3952), apart from
// the total of what Mergepace prevented.
func TestCountPreventedSelfHealed(t *testing.T) {
	t.Parallel()
	got := CountPrevented([]Event{
		prevEv(1, events.WatchdogHealed, "", "idle_team"),
		prevEv(2, events.WatchdogHealed, "", "idle_team"),
		prevEv(3, events.WatchdogHealed, "", "merge_stop_stale"),
		prevEv(4, events.WatchdogHealed, "", ""), // no invariant: not counted
	}, at(0), at(100))
	if got.SelfHealed["idle_team"] != 2 || got.SelfHealed["merge_stop_stale"] != 1 || got.SelfHealedTotal() != 3 || got.Total() != 0 {
		t.Fatalf("got %+v", got)
	}
	if !slices.Contains(PreventedKinds, events.WatchdogHealed) {
		t.Fatal("the store doesn't read watchdog_healed")
	}
}
