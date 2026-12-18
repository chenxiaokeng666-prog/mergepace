package stats

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

// stopStore is a fakeStore that also tells when nothing could merge.
type stopStore struct {
	*fakeStore
	evs      []events.Event
	err      error
	from, to time.Time
}

func (s *stopStore) PauseEvents(_ context.Context, _ string, from, to time.Time) ([]events.Event, error) {
	s.from, s.to = from, to
	return s.evs, s.err
}

// The worker reads the stop events from the oldest event it has (a pull
// request opened before the window) and turns them into periods; a store
// that can't give them, or can't be read, leaves nothing out (#5623).
func TestStopsFor(t *testing.T) {
	t.Parallel()
	opened := wnow.Add(-72 * time.Hour)
	evs := []Event{{Event: events.Event{At: wnow.Add(-time.Hour)}}, {Event: events.Event{At: opened}}}
	st := &stopStore{fakeStore: &fakeStore{}, evs: []events.Event{
		{Kind: events.MergeHoldStarted, At: wnow.Add(-50 * time.Hour)},
		{Kind: events.MergeHoldEnded, At: wnow.Add(-10 * time.Hour)},
	}}
	w := &Worker{Store: st}
	got := w.stopsFor(context.Background(), "acme/app", evs, wnow)
	want := []events.StopPeriod{{From: wnow.Add(-50 * time.Hour), To: wnow.Add(-10 * time.Hour)}}
	if !reflect.DeepEqual(got, want) || !st.from.Equal(opened) || !st.to.Equal(wnow) {
		t.Fatalf("periods %v read from %v to %v, want %v from %v to %v", got, st.from, st.to, want, opened, wnow)
	}
	var warned int
	w.Log = func(string, ...any) { warned++ }
	st.err = errors.New("down")
	if got := w.stopsFor(context.Background(), "acme/app", evs, wnow); got != nil || warned != 1 {
		t.Fatalf("unreadable: %v, %d warnings", got, warned)
	}
	w.Store = &fakeStore{}
	if got := w.stopsFor(context.Background(), "acme/app", evs, wnow); got != nil {
		t.Fatalf("a store without stop events: %v", got)
	}
}

// levelStopStore also tells when the repository's project or organization
// was paused.
type levelStopStore struct {
	*stopStore
	periods []events.StopPeriod
	lerr    error
	lfrom   time.Time
}

func (s *levelStopStore) LevelPausePeriods(_ context.Context, _ string, from, _ time.Time) ([]events.StopPeriod, error) {
	s.lfrom = from
	return s.periods, s.lerr
}

// A project's or organization's pause counts like the repository's own, once
// where they overlap; an unreadable source leaves only itself out (#5727).
func TestStopsForLevels(t *testing.T) {
	t.Parallel()
	opened := wnow.Add(-72 * time.Hour)
	evs := []Event{{Event: events.Event{At: opened}}}
	own := &stopStore{fakeStore: &fakeStore{}, evs: []events.Event{
		{Kind: events.MergeHoldStarted, At: wnow.Add(-50 * time.Hour)},
		{Kind: events.MergeHoldEnded, At: wnow.Add(-40 * time.Hour)},
	}}
	st := &levelStopStore{stopStore: own, periods: []events.StopPeriod{
		{From: wnow.Add(-45 * time.Hour), To: wnow.Add(-30 * time.Hour)}, // a project pause, overlapping
		{From: wnow.Add(-20 * time.Hour), To: wnow.Add(-10 * time.Hour)}, // an organization pause
	}}
	w := &Worker{Store: st}
	got := w.stopsFor(context.Background(), "acme/app", evs, wnow)
	want := []events.StopPeriod{
		{From: wnow.Add(-50 * time.Hour), To: wnow.Add(-30 * time.Hour)},
		{From: wnow.Add(-20 * time.Hour), To: wnow.Add(-10 * time.Hour)},
	}
	if !reflect.DeepEqual(got, want) || !st.lfrom.Equal(opened) {
		t.Fatalf("periods %v (read from %v), want %v from %v", got, st.lfrom, want, opened)
	}
	var warned int
	w.Log = func(string, ...any) { warned++ }
	st.lerr = errors.New("down")
	if got := w.stopsFor(context.Background(), "acme/app", evs, wnow); len(got) != 1 || warned != 1 {
		t.Fatalf("levels unreadable: %v, %d warnings, want the repository's own only", got, warned)
	}
}
