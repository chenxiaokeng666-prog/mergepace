package events

import (
	"testing"
	"time"
)

// Main failing is a stop period from main_red to the next main_green, and
// it joins a pause that overlaps it (#6497).
func TestStopPeriodsMainRed(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	h := func(n int) time.Time { return t0.Add(time.Duration(n) * time.Hour) }
	evs := []Event{
		{Kind: MainRed, At: h(1)},
		{Kind: MainRed, At: h(2)}, // still red: no new period
		{Kind: PausedEverything, At: h(4)},
		{Kind: MainGreen, At: h(6)},
		{Kind: ResumedEverything, At: h(8)},
		{Kind: MainRed, At: h(20)}, // still red at the end
	}
	got := StopPeriods(evs, h(24))
	want := []StopPeriod{{h(1), h(8)}, {h(20), h(24)}}
	if len(got) != len(want) {
		t.Fatalf("periods = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("period %d = %v, want %v", i, got[i], want[i])
		}
	}
	// A green with no red before it adds nothing.
	if got := StopPeriods([]Event{{Kind: MainGreen, At: h(1)}}, h(5)); len(got) != 0 {
		t.Errorf("lone main_green gave %v", got)
	}
}
