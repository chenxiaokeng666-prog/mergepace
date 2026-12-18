package stats

import (
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

func TestMainRedEpisodes(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	at := func(h int) time.Time { return now.Add(-time.Duration(h) * time.Hour) }
	ev := func(h int, kind string, pr int, detail string) events.Event {
		return events.Event{At: at(h), Kind: kind, PR: pr, Detail: detail}
	}
	evs := []events.Event{
		// Fixed: a pull request merged while red.
		ev(100, events.MainRed, 7, "aaaaaaaaaaaaXX"),
		ev(99, events.PRMerged, 8, ""),
		ev(98, events.MainGreen, 0, "bbbbbbbbbbbb"),
		ev(97, events.PRRerunAfterMain, 12, "after green"),
		// Flaky: green again, no merge.
		ev(90, events.MainRed, 0, "cccccccccccc"),
		ev(89, events.MainGreen, 0, ""),
		// Reverted.
		ev(80, events.MainRed, 9, "dddddddddddd"),
		ev(79, events.AutoReverted, 9, "51"),
		ev(78, events.PRMerged, 10, ""),
		ev(77, events.MainGreen, 0, ""),
		// Two reds in a row: one episode; a rerun marks it flaky and names the held pull request.
		ev(70, events.MainRed, 0, "eeeeeeeeeeee"),
		ev(69, events.MainRed, 0, "ffffffffffff"),
		ev(67, events.MainGreen, 0, ""),
		// Reruns come after the green, as in production; one repeats.
		ev(66, events.PRRerunAfterMain, 12, "x"),
		ev(66, events.PRRerunAfterMain, 12, "y"),
		ev(66, events.PRRerunAfterMain, 14, "z"),
		// A merge with main green is no part of any episode.
		ev(60, events.PRMerged, 13, ""),
		// Still open.
		ev(5, events.MainRed, 0, "gggggggggggg"),
	}
	// Any order.
	evs[0], evs[len(evs)-1] = evs[len(evs)-1], evs[0]

	got := MainRedEpisodes(evs, now)
	want := []struct {
		cause  string
		open   bool
		commit string
		pr     int
	}{
		{CauseFixed, false, "aaaaaaaaaaaa", 7},
		{CauseFlaky, false, "cccccccccccc", 0},
		{CauseReverted, false, "dddddddddddd", 9},
		{CauseFlaky, false, "eeeeeeeeeeee", 0},
		{CauseUnknown, true, "gggggggggggg", 0},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d episodes, want %d: %+v", len(got), len(want), got)
	}
	for i, w := range want {
		g := got[i]
		if g.Cause != w.cause || g.Open != w.open || g.Commit != w.commit || g.BrokenBy != w.pr {
			t.Errorf("episode %d = %+v, want %+v", i, g, w)
		}
	}
	if !got[4].End.IsZero() {
		t.Errorf("open episode has an end: %v", got[4].End)
	}
	if h := got[3].Held; len(h) != 2 || h[0] != 12 || h[1] != 14 {
		t.Errorf("Held = %v, want [12 14]", h)
	}
	// PR 12 is held by two episodes: it is in each.
	if h := got[0].Held; len(h) != 1 || h[0] != 12 {
		t.Errorf("Held = %v, want [12]", h)
	}
	if len(got[1].Held) != 0 {
		t.Errorf("Held = %v, want none", got[1].Held)
	}
	// A rerun after green does not turn a fixed episode flaky.
	if got[0].Cause != CauseFixed {
		t.Errorf("cause = %s, want fixed", got[0].Cause)
	}
}

func TestMainRedEpisodesEmptyAndCap(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	if got := MainRedEpisodes(nil, now); len(got) != 0 {
		t.Fatalf("empty period gave %+v", got)
	}
	var evs []events.Event
	for i := 0; i < MaxRedEpisodes+5; i++ {
		t0 := now.Add(-time.Duration(i+1) * time.Hour)
		evs = append(evs,
			events.Event{At: t0, Kind: events.MainRed},
			events.Event{At: t0.Add(time.Minute), Kind: events.MainGreen})
	}
	got := MainRedEpisodes(evs, now)
	if len(got) != MaxRedEpisodes {
		t.Fatalf("got %d, want %d", len(got), MaxRedEpisodes)
	}
	if !got[len(got)-1].Start.Equal(now.Add(-time.Hour)) {
		t.Errorf("newest episode dropped: %v", got[len(got)-1].Start)
	}
}

// The 12 Dec case: 10 reds, most green again with no merge.
func TestMainRedEpisodes12Dec(t *testing.T) {
	t.Parallel()
	day := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	now := day.Add(24 * time.Hour)
	var evs []events.Event
	for i := 0; i < 10; i++ {
		s := day.Add(time.Duration(i) * 2 * time.Hour)
		evs = append(evs, events.Event{At: s, Kind: events.MainRed}, events.Event{At: s.Add(30 * time.Minute), Kind: events.MainGreen})
	}
	// One of them had a merge while red.
	evs = append(evs, events.Event{At: day.Add(10 * time.Minute), Kind: events.PRMerged, PR: 3})
	got := MainRedEpisodes(evs, now)
	if len(got) != 10 {
		t.Fatalf("got %d episodes, want 10", len(got))
	}
	flaky := 0
	for _, g := range got {
		if g.Cause == CauseFlaky {
			flaky++
		}
	}
	if flaky != 9 || got[0].Cause != CauseFixed {
		t.Errorf("flaky = %d, first = %s; want 9 flaky and first fixed", flaky, got[0].Cause)
	}
}

func TestSummarizeRed(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC) // a Monday
	d := func(day, h int) time.Time { return time.Date(2026, 12, day, h, 0, 0, 0, time.UTC) }
	eps := []RedEpisode{
		{Start: d(11, 22), End: d(12, 2), Cause: CauseFlaky},  // 4 h across two days; Friday: week of 7 Dec
		{Start: d(13, 10), End: d(13, 12), Cause: CauseFixed}, // 2 h; Sunday: same week
		{Start: d(14, 10), Open: true, Cause: CauseUnknown},   // 2 h so far; Monday: next week
	}
	s := SummarizeRed(eps, d(11, 0), now, now)
	if s.Episodes != 3 || s.FlakyShare != 1.0/3 {
		t.Errorf("Episodes/FlakyShare = %d/%v", s.Episodes, s.FlakyShare)
	}
	if s.RedPerDay[d(11, 0)] != 2*time.Hour || s.RedPerDay[d(12, 0)] != 2*time.Hour || s.RedPerDay[d(14, 0)] != 2*time.Hour {
		t.Errorf("RedPerDay = %v", s.RedPerDay)
	}
	if s.PerWeek[d(7, 0)] != 2 || s.PerWeek[d(14, 0)] != 1 {
		t.Errorf("PerWeek = %v", s.PerWeek)
	}
	if s.MedianToGreen != 3*time.Hour { // 4 h and 2 h
		t.Errorf("MedianToGreen = %v", s.MedianToGreen)
	}
	if e := SummarizeRed(nil, d(1, 0), now, now); e.Episodes != 0 || e.MedianToGreen != 0 || len(e.RedPerDay) != 0 {
		t.Errorf("empty summary = %+v", e)
	}
}
