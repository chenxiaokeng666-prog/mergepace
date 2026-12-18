package dispatch

import (
	"testing"
	"time"
)

// Only a planner run that wrote no task counts toward planner_daily (#4700):
// one during which a task was first seen in the ready list doesn't.
func TestPlannerDailyCountsOnlyEmptyRuns(t *testing.T) {
	t.Parallel()
	// two runs: #1 five hours ago for an hour, #2 four hours ago for an hour.
	runs := func() []Start {
		a, b := plannerStart("#1", ago(5*time.Hour)), plannerStart("#2", ago(4*time.Hour))
		a.EndedAt, b.EndedAt = ago(4*time.Hour), ago(3*time.Hour)
		return []Start{a, b}
	}
	tests := []struct {
		name   string
		seen   []time.Time
		unread bool
		start  bool
	}{
		{name: "two empty runs use up a ceiling of 2", start: false},
		{name: "a task seen while the first ran frees it", seen: []time.Time{ago(4*time.Hour + 30*time.Minute)}, start: true},
		{name: "a task seen while the second ran frees it", seen: []time.Time{ago(3*time.Hour + 30*time.Minute)}, start: true},
		{name: "a task seen before the runs frees none", seen: []time.Time{ago(6 * time.Hour)}, start: false},
		{name: "a task seen after a run ended frees none of them", seen: []time.Time{ago(2 * time.Hour)}, start: false},
		{name: "times that couldn't be read count every run", seen: []time.Time{ago(4*time.Hour + 30*time.Minute)}, unread: true, start: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := plannerBase()
			f.PlannerDaily = 2
			f.Questions[0].At = ago(time.Minute)
			f.Starts = runs()
			f.PlannerSeen, f.PlannerSeenUnread = tt.seen, tt.unread
			d := Decide(f)
			if got := len(d.Starts) == 1 && d.Starts[0].Role == RolePlanner; got != tt.start {
				t.Fatalf("started a planner = %v, want %v (held %+v)", got, tt.start, d.Held)
			}
		})
	}
}

// A run still going is judged up to now, and one that never reported up to
// its time limit.
func TestPlannerRunEnd(t *testing.T) {
	t.Parallel()
	f := plannerBase()
	d := &decider{f: f}
	running := Start{Role: RolePlanner, Rule: RulePlanner, At: ago(time.Hour)}
	d.f.PlannerSeen = []time.Time{ago(10 * time.Minute)}
	if d.plannerCounts(running) {
		t.Error("a run still going that saw a task counts")
	}
	old := Start{Role: RolePlanner, Rule: RulePlanner, At: ago(10 * time.Hour)}
	d.f.PlannerSeen = []time.Time{ago(8 * time.Hour)} // 2 hours in: inside its 3
	if d.plannerCounts(old) {
		t.Error("a run that never reported counts although a task was seen within its limit")
	}
	d.f.PlannerSeen = []time.Time{ago(5 * time.Hour)} // 5 hours in: past its limit
	if !d.plannerCounts(old) {
		t.Error("a task seen after the run's limit freed it")
	}
}

// Builders idle for lack of tasks (free tasks under the pace target): with
// the ceiling of 2 and two earlier runs that each wrote tasks, the runway
// planner is started; had both written nothing, it would hold.
func TestRunwayStartsWhenEarlierRunsWroteTasks(t *testing.T) {
	t.Parallel()
	for _, wrote := range []bool{true, false} {
		f := runwayBase()
		f.PlannerDaily = 2
		a, b := plannerStart("#1", ago(5*time.Hour)), plannerStart("#2", ago(4*time.Hour))
		a.EndedAt, b.EndedAt = ago(4*time.Hour), ago(3*time.Hour)
		f.Starts = []Start{a, b}
		if wrote {
			f.PlannerSeen = []time.Time{ago(4*time.Hour + 30*time.Minute), ago(3*time.Hour + 30*time.Minute)}
		}
		d := Decide(f)
		started := len(d.Starts) == 1 && d.Starts[0].Rule == RuleRunway
		if started != wrote {
			t.Errorf("earlier runs wrote tasks = %v: runway planner started = %v (held %+v)", wrote, started, d.Held)
		}
	}
}
