package stats

import (
	"testing"
	"time"
)

func TestMergeFlow(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	merged := func(ago time.Duration, testsSec float64, runs int, workSec float64) Pull {
		return Pull{Outcome: OutcomeMerged, Ended: now.Add(-ago),
			Seconds: map[string]float64{PartTests: testsSec, PartWorking: workSec, PartMerge: 9999, PartAgent: 9999},
			Started: map[string]int{PartTests: runs}}
	}
	rows := []Pull{
		merged(time.Hour, 600, 2, 3600),    // 5 min a run, 1.17 h to ready
		merged(2*time.Hour, 900, 3, 7200),  // 5 min a run, 2.25 h
		merged(3*time.Hour, 1200, 2, 3600), // 10 min a run, 1.33 h
		merged(8*24*time.Hour, 60, 1, 60),  // older than 7 days: left out
		{Outcome: OutcomeClosed, Ended: now.Add(-time.Hour), Seconds: map[string]float64{PartTests: 1}, Started: map[string]int{PartTests: 1}},
		{Outcome: OutcomeOpen, Seconds: map[string]float64{PartTests: 1}, Started: map[string]int{PartTests: 1}},
	}
	f := MergeFlow(rows, now)
	if f.Merges != 3 {
		t.Fatalf("merges %d, want 3 (not the closed, open or older ones)", f.Merges)
	}
	if f.CIMinutes != 5 {
		t.Errorf("CI minutes %v, want the median 5", f.CIMinutes)
	}
	// Waiting for an agent and for the merge don't count toward ready.
	if want := 4800.0 / 3600; f.ReadyHours < want-0.01 || f.ReadyHours > want+0.01 {
		t.Errorf("ready hours %v, want about %v", f.ReadyHours, want)
	}
	if got := MergeFlow(nil, now); got.Merges != 0 || got.CIMinutes != 0 || got.ReadyHours != 0 {
		t.Errorf("no rows: %+v, want zeros (unknown)", got)
	}
}

func TestSuggestMergeLimit(t *testing.T) {
	t.Parallel()
	for _, s := range Suggest(SuggestInput{MergeCIMinutes: 9}) {
		if s.ID == SuggestMergeLimit {
			t.Fatalf("shown while merging isn't the limit: %+v", s)
		}
	}
	s := only(t, SuggestInput{MergeLimit: 6, MergeCIMinutes: 9}, SuggestMergeLimit)
	if s.Sentence != "Each merge waits for 9 min of CI: make it faster or use the merge queue." || s.Kind != KindAsk || s.Action() != ActionHost {
		t.Fatalf("suggestion %+v", s)
	}
}
