package stats

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

// openWorld sets up one open pull request (#5) with a last event 10 minutes
// before wnow, missing from the router's list, read at readAt.
func openWorld(readAt time.Time, listed []OpenPull) (*fakeStore, *Worker) {
	ev := func(m int, kind string, pr int, detail string) Event {
		return Event{ID: int64(m + 1), Event: events.Event{At: wnow.Add(time.Duration(m) * time.Minute), Repo: "acme/app", Kind: kind, PR: pr, Detail: detail}}
	}
	f := &fakeStore{evs: map[string][]Event{"acme/app": {
		ev(-30, events.PROpened, 5, "agent"),
		ev(-10, events.PRPhase, 5, "tests abc 1 tests"),
	}}}
	w, _ := newWorker(f)
	w.OpenPulls = func(string) ([]OpenPull, bool) { return listed, true }
	w.OpenAt = func(string) (time.Time, bool) { return readAt, true }
	return f, w
}

func TestMissingFromNewerListEndsUnknown(t *testing.T) {
	read := wnow.Add(-time.Minute)
	f, w := openWorld(read, nil)
	if err := w.Refresh(context.Background(), "acme/app", wnow); err != nil {
		t.Fatal(err)
	}
	r := f.saved[0]
	if len(r.Pulls) != 1 || r.Pulls[0].Outcome != OutcomeUnknownEnd || !r.Pulls[0].Ended.Equal(read) {
		t.Fatalf("pulls = %+v", r.Pulls)
	}
	day := time.Date(2026, 11, 6, 0, 0, 0, 0, time.UTC)
	if len(r.Incomplete) != 1 || !r.Incomplete[0].Equal(day) {
		t.Errorf("incomplete = %v, want [%v]", r.Incomplete, day)
	}
}

func TestMissingFromOlderListStaysOpen(t *testing.T) {
	f, w := openWorld(wnow.Add(-20*time.Minute), nil) // read before the last event
	if err := w.Refresh(context.Background(), "acme/app", wnow); err != nil {
		t.Fatal(err)
	}
	r := f.saved[0]
	if r.Pulls[0].Outcome != OutcomeOpen || len(r.Incomplete) != 0 {
		t.Errorf("pull = %+v, incomplete = %v; want open and none", r.Pulls[0], r.Incomplete)
	}
}

func TestListedPullStaysOpen(t *testing.T) {
	f, w := openWorld(wnow.Add(-time.Minute), []OpenPull{{Number: 5, Agent: true}})
	if err := w.Refresh(context.Background(), "acme/app", wnow); err != nil {
		t.Fatal(err)
	}
	if f.saved[0].Pulls[0].Outcome != OutcomeOpen {
		t.Errorf("outcome = %q", f.saved[0].Pulls[0].Outcome)
	}
}

func TestListOf1000IsNotReconciled(t *testing.T) {
	var list []OpenPull
	for i := 100; i < 100+MaxOpenList; i++ {
		list = append(list, OpenPull{Number: i, Agent: true})
	}
	f, w := openWorld(wnow.Add(-time.Minute), list)
	if err := w.Refresh(context.Background(), "acme/app", wnow); err != nil {
		t.Fatal(err)
	}
	for _, p := range f.saved[0].Pulls {
		if p.PR == 5 && p.Outcome != OutcomeOpen {
			t.Errorf("#5 outcome = %q, want open (list may be cut off)", p.Outcome)
		}
	}
	if len(f.saved[0].Incomplete) != 0 {
		t.Errorf("incomplete = %v", f.saved[0].Incomplete)
	}
}

func TestLostDaysAreMarked(t *testing.T) {
	f, w := openWorld(wnow.Add(-20*time.Minute), nil)
	today := time.Date(2026, 11, 6, 0, 0, 0, 0, time.UTC)
	w.LostDays = func(string) []time.Time { return []time.Time{today, today.AddDate(0, 0, -30)} }
	if err := w.Refresh(context.Background(), "acme/app", wnow); err != nil {
		t.Fatal(err)
	}
	if got := f.saved[0].Incomplete; len(got) != 1 || !got[0].Equal(today) {
		t.Errorf("incomplete = %v, want only today (the other day has no row)", got)
	}
}

func TestNoticedTimeAndMarkSurviveLaterRefreshes(t *testing.T) {
	read := wnow.Add(-time.Minute)
	f, w := openWorld(read, nil)
	ctx := context.Background()
	if err := w.Refresh(ctx, "acme/app", wnow); err != nil {
		t.Fatal(err)
	}
	// A newer list read, and the next UTC day: the pull request keeps the
	// first noticed time and the first day stays marked.
	later := wnow.Add(26 * time.Hour)
	w.OpenAt = func(string) (time.Time, bool) { return later.Add(-time.Minute), true }
	if err := w.Refresh(ctx, "acme/app", later); err != nil {
		t.Fatal(err)
	}
	r := f.saved[1]
	if len(r.Pulls) != 1 || !r.Pulls[0].Ended.Equal(read) {
		t.Fatalf("ended = %+v, want the first noticed time %v", r.Pulls, read)
	}
	day := time.Date(2026, 11, 6, 0, 0, 0, 0, time.UTC)
	if !slices.ContainsFunc(r.Incomplete, day.Equal) {
		t.Errorf("incomplete = %v, want %v kept", r.Incomplete, day)
	}
	if !f.marks[day] {
		t.Errorf("saved mark of %v was cleared", day)
	}
}

func TestMarkSurvivesRestart(t *testing.T) {
	f, w := openWorld(wnow.Add(-time.Minute), nil)
	ctx := context.Background()
	if err := w.Refresh(ctx, "acme/app", wnow); err != nil {
		t.Fatal(err)
	}
	// A new worker (LostDays and everything in memory is gone) over the same store.
	w2, _ := newWorker(f)
	w2.OpenPulls = func(string) ([]OpenPull, bool) { return nil, true }
	w2.OpenAt = func(string) (time.Time, bool) { return wnow.Add(time.Minute), true }
	if err := w2.Refresh(ctx, "acme/app", wnow.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	day := time.Date(2026, 11, 6, 0, 0, 0, 0, time.UTC)
	if !f.marks[day] {
		t.Errorf("mark of %v lost after a restart", day)
	}
}

func TestMarkedDayWithoutAgentRowIsSaved(t *testing.T) {
	// The pull request opened and ended unseen on a day with no other
	// events: the day still gets its (agentless) row, flagged.
	f, w := openWorld(wnow.Add(-time.Minute), nil)
	now := wnow.Add(30 * time.Hour)
	at := now.Add(-time.Minute)
	w.OpenAt = func(string) (time.Time, bool) { return at, true }
	if err := w.Refresh(context.Background(), "acme/app", now); err != nil {
		t.Fatal(err)
	}
	r := f.saved[0]
	day := time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, time.UTC)
	i := slices.IndexFunc(r.Days, func(d Day) bool { return d.Date.Equal(day) })
	if i < 0 {
		t.Fatalf("no row for %v in %v", day, r.Days)
	}
	if !slices.ContainsFunc(r.Incomplete, day.Equal) {
		t.Errorf("incomplete = %v, want %v", r.Incomplete, day)
	}
}
