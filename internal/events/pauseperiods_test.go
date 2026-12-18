package events

import (
	"testing"
	"time"
)

func stopEv(kind string, at time.Time, detail string) Event {
	return Event{Repo: "acme/app", Kind: kind, At: at, Detail: detail}
}

// Periods end at a Resume or at their "until", whichever came first; a
// pause that began before the window still counts; holds after a bad merge
// end at their end or a person's resume; overlaps count once.
func TestStopPeriods(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	h := func(n int) time.Time { return t0.Add(time.Duration(n) * time.Hour) }
	end := h(100)
	until := func(n int) string { return "until " + h(n).Format(time.RFC3339) }
	cases := []struct {
		name string
		evs  []Event
		want []StopPeriod
	}{
		{"none", nil, nil},
		{"resumed", []Event{stopEv(PausedEverything, h(0), ""), stopEv(ResumedEverything, h(48), "")}, []StopPeriod{{h(0), h(48)}}},
		{"still paused", []Event{stopEv(PausedEverything, h(90), "")}, []StopPeriod{{h(90), end}}},
		{"until came first", []Event{stopEv(PausedEverything, h(0), until(10)), stopEv(ResumedEverything, h(11), "until reached")}, []StopPeriod{{h(0), h(10)}}},
		{"until came, no resume event", []Event{stopEv(PausedEverything, h(0), until(10)), stopEv(PausedEverything, h(20), "")}, []StopPeriod{{h(0), h(10)}, {h(20), end}}},
		{"until moved later", []Event{stopEv(PausedEverything, h(0), until(10)), stopEv(PauseUntilChanged, h(5), "until a person resumes"), stopEv(ResumedEverything, h(30), "")}, []StopPeriod{{h(0), h(30)}}},
		{"hold ended", []Event{stopEv(MergeHoldStarted, h(0), "#7"), stopEv(MergeHoldEnded, h(3), "")}, []StopPeriod{{h(0), h(3)}}},
		{"hold resumed by a person", []Event{stopEv(MergeHoldStarted, h(0), ""), stopEv(MergeResumed, h(2), "#7")}, []StopPeriod{{h(0), h(2)}}},
		{"hold still on", []Event{stopEv(MergeHoldStarted, h(95), "")}, []StopPeriod{{h(95), end}}},
		{"hold and pause overlap", []Event{stopEv(MergeHoldStarted, h(0), ""), stopEv(PausedEverything, h(2), ""), stopEv(MergeHoldEnded, h(5), ""), stopEv(ResumedEverything, h(8), "")}, []StopPeriod{{h(0), h(8)}}},
		{"hold inside a pause", []Event{stopEv(PausedEverything, h(0), ""), stopEv(MergeHoldStarted, h(2), ""), stopEv(MergeHoldEnded, h(3), ""), stopEv(ResumedEverything, h(8), "")}, []StopPeriod{{h(0), h(8)}}},
		{"an end with no start adds nothing", []Event{stopEv(MergeHoldEnded, h(3), ""), stopEv(ResumedEverything, h(4), "")}, nil},
	}
	for _, c := range cases {
		got := StopPeriods(c.evs, end)
		if len(got) != len(c.want) {
			t.Errorf("%s: periods = %v, want %v", c.name, got, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%s: period %d = %v, want %v", c.name, i, got[i], c.want[i])
			}
		}
	}
}

func TestUnstopped(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	h := func(n int) time.Time { return t0.Add(time.Duration(n) * time.Hour) }
	ps := []StopPeriod{{h(2), h(4)}, {h(8), h(30)}}
	if got := Unstopped(ps, h(0), h(10)); got != 6*time.Hour {
		t.Errorf("Unstopped = %v, want 6h", got)
	}
	if got := Unstopped(ps, h(9), h(12)); got != 0 {
		t.Errorf("all inside a period = %v, want 0", got)
	}
	if got := Unstopped(nil, h(0), h(5)); got != 5*time.Hour {
		t.Errorf("no periods = %v, want 5h", got)
	}
}

// JoinPeriods sorts and joins overlapping or touching periods, so a level's
// pause and the repository's own count once (#5711).
func TestJoinPeriods(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	h := func(n int) time.Time { return t0.Add(time.Duration(n) * time.Hour) }
	got := JoinPeriods([]StopPeriod{{h(20), h(30)}, {h(0), h(10)}, {h(5), h(12)}, {h(30), h(31)}, {h(40), h(41)}})
	want := []StopPeriod{{h(0), h(12)}, {h(20), h(31)}, {h(40), h(41)}}
	if len(got) != len(want) {
		t.Fatalf("JoinPeriods = %+v, want %+v", got, want)
	}
	for i := range want {
		if !got[i].From.Equal(want[i].From) || !got[i].To.Equal(want[i].To) {
			t.Fatalf("JoinPeriods = %+v, want %+v", got, want)
		}
	}
	if JoinPeriods(nil) != nil {
		t.Error("JoinPeriods(nil) isn't empty")
	}
}
