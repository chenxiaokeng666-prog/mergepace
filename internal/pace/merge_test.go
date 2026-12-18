package pace

import (
	"strings"
	"testing"
)

func TestCeiling(t *testing.T) {
	t.Parallel()
	flow := MergeFlow{Merges: 30, CIMinutes: 5, ReadyHours: 2}
	c, ok := Ceiling(flow, true)
	if !ok || c.PerHour != 12 || c.Agents() != 24 || c.Hourly() != 12 {
		t.Fatalf("ceiling %+v ok %v, want 12 an hour and 24 agents", c, ok)
	}
	for name, tc := range map[string]struct {
		f  MergeFlow
		up bool
	}{
		"rule off or unknown":  {flow, false},
		"under 20 merges":      {MergeFlow{Merges: 19, CIMinutes: 5, ReadyHours: 2}, true},
		"no CI time known":     {MergeFlow{Merges: 30, ReadyHours: 2}, true},
		"no hours to ready":    {MergeFlow{Merges: 30, CIMinutes: 5}, true},
		"nothing measured yet": {MergeFlow{}, true},
	} {
		if _, ok := Ceiling(tc.f, tc.up); ok {
			t.Errorf("%s: got a ceiling, want unknown (today's pace)", name)
		}
	}
	// Slow CI and quick work: still room for one agent.
	if c, _ := Ceiling(MergeFlow{Merges: 20, CIMinutes: 120, ReadyHours: 0.5}, true); c.Agents() != 1 {
		t.Errorf("agents %d, want at least 1", c.Agents())
	}
}

func TestNextCappedByMergeCeiling(t *testing.T) {
	t.Parallel()
	l := Limits{TargetMergeHours: 2, Min: 1, Max: 100}
	healthy := Signals{MergeHours: 1}
	ceil := &MergeCeiling{PerHour: 12, ReadyHours: 2} // 24 agents

	if d := Next(10, healthy, l); d.Agents != 11 || d.MergesPerHour != 0 {
		t.Fatalf("without a ceiling %+v, want today's 11", d)
	}
	s := healthy
	s.Merge = ceil
	if d := Next(10, s, l); d.Agents != 11 || d.MergesPerHour != 0 {
		t.Fatalf("under the ceiling %+v, want 11 and no limit", d)
	}
	d := Next(30, s, l)
	if d.Agents != 24 || d.MergesPerHour != 12 || !strings.Contains(d.Reason, "merging is the limit: about 12 an hour") {
		t.Fatalf("over the ceiling %+v, want 24 agents, 12 an hour and the reason", d)
	}
	// The floor wins over the ceiling.
	l.Min = 30
	if d := Next(30, s, l); d.Agents != 30 {
		t.Fatalf("with a floor of 30: %+v, want 30", d)
	}
}

// With the merge train on, the ceiling is train size × 60 ÷ the train's CI
// minutes, with no up-to-date rule (#5872).
func TestTrainCeiling(t *testing.T) {
	t.Parallel()
	flow := MergeFlow{Merges: 30, CIMinutes: 5, ReadyHours: 2}
	c, ok := TrainCeiling(flow, 6, 12)
	if !ok || c.PerHour != 30 || c.Agents() != 60 || c.ReadyHours != 2 {
		t.Fatalf("ceiling %+v ok %v, want 30 an hour (6 × 60 ÷ 12)", c, ok)
	}
	for name, tc := range map[string]struct {
		f    MergeFlow
		size int
		mins float64
	}{
		"size under 2":      {flow, 1, 12},
		"no train minutes":  {flow, 6, 0},
		"under 20 merges":   {MergeFlow{Merges: 19, ReadyHours: 2}, 6, 12},
		"no hours to ready": {MergeFlow{Merges: 30}, 6, 12},
	} {
		if _, ok := TrainCeiling(tc.f, tc.size, tc.mins); ok {
			t.Errorf("%s: got a ceiling, want unknown", name)
		}
	}
}
