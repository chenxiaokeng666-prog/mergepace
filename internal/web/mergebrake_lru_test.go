package web

import (
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/mergerule"
	"github.com/mergepace/mergepace/internal/settings"
)

// brakeLRUServer is a server with no saved settings, so the brake keeps its
// stops in memory.
func brakeLRUServer(now time.Time) *Server {
	return &Server{Events: &events.Log{}, Now: func() time.Time { return now }, Log: slog.New(slog.DiscardHandler)}
}

// With each of the brake's caches full of one organization's repositories,
// another organization's stop, decisions and held pull request kept a
// moment ago are still there (#5567).
func TestMergeBrakeCachesEvictPerOrganization(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	red := now.Add(-time.Minute)
	s := brakeLRUServer(now)

	s.noteHeld("Acme/App", 42)
	s.saveStop("acme/app", nil, &settings.MergeStop{PR: 41, Since: red})
	if !s.badMergeOnce("acme/app", events.Event{At: red, Kind: events.MainRed, PR: 41}) {
		t.Fatal("a red after a merge that can't be found: not bad")
	}
	if s.badMergeOnce("acme/lib", events.Event{At: red, Kind: events.MainRed}) {
		t.Fatal("a red naming no pull request with no agent merge: bad")
	}

	for i := range brakeHeldRepos + 1 {
		s.noteHeld(fmt.Sprintf("Big/r%d", i), 1)
	}
	for i := range brakeStopsMax + 1 {
		repo := fmt.Sprintf("big/r%d", i)
		s.saveStop(repo, nil, &settings.MergeStop{PR: 1, Since: red})
		s.badMergeOnce(repo, events.Event{At: red, Kind: events.MainRed, PR: 1})
		s.badMergeOnce(repo, events.Event{At: red, Kind: events.MainRed})
	}

	q := s.queue()
	q.mu.Lock()
	b := q.brakeLocked()
	_, held := b.heldPRs("acme/app")[42]
	d, bad := b.bad.Get("acme/app")
	_, unnamed := b.unnamed.Get("acme/lib")
	_, oldHeld := b.held.Get("big/r0")
	_, newHeld := b.held.Get(fmt.Sprintf("big/r%d", brakeHeldRepos))
	_, oldStop := b.stops.Get("big/r0")
	_, newStop := b.stops.Get(fmt.Sprintf("big/r%d", brakeStopsMax))
	lens := []int{b.held.Len(), b.stops.Len(), b.bad.Len(), b.unnamed.Len()}
	q.mu.Unlock()

	if !held {
		t.Fatal("another organization's held pull request was dropped")
	}
	if m := s.savedStop("acme/app"); !m.On() || m.PR != 41 {
		t.Fatalf("another organization's stop: %+v", m)
	}
	if !bad || !d.bad || d.pr != 41 {
		t.Fatalf("another organization's decision: %+v %v", d, bad)
	}
	if !unnamed {
		t.Fatal("another organization's \"not bad\" was dropped")
	}
	if oldHeld || oldStop || !newHeld || !newStop {
		t.Fatalf("the busiest organization: oldest held %v, oldest stop %v kept; newest held %v, newest stop %v kept", oldHeld, oldStop, newHeld, newStop)
	}
	if want := []int{brakeHeldRepos, brakeStopsMax, brakeStopsMax, brakeStopsMax}; fmt.Sprint(lens) != fmt.Sprint(want) {
		t.Fatalf("sizes %v, want %v (none starts again from empty)", lens, want)
	}
}

// A stop evicted from memory never lets a merge through: the next merge
// decision works it out again from the event log, as after a restart.
func TestEvictedStopIsWorkedOutAgain(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	red := now.Add(-time.Hour)
	s := brakeLRUServer(now)
	s.Events.Add(events.Event{At: red.Add(-10 * time.Minute), Repo: "acme/app", Kind: events.PRMerged, PR: 41, Detail: "agent claude/y"})
	s.Events.Add(events.Event{At: red, Repo: "acme/app", Kind: events.MainRed, PR: 41, Detail: "bad0bad0bad0"})
	policy := mergerule.Default()
	if stop, known := s.mergeStop("acme/app", policy); !known || !stop.On() || stop.PR != 41 {
		t.Fatalf("before: %+v %v, want the stop for #41", stop, known)
	}
	// The same organization's other repositories push it out.
	for i := range brakeStopsMax {
		repo := fmt.Sprintf("acme/r%d", i)
		s.saveStop(repo, nil, &settings.MergeStop{PR: 1, Since: red})
		s.badMergeOnce(repo, events.Event{At: red, Kind: events.MainRed, PR: 1})
	}
	q := s.queue()
	q.mu.Lock()
	_, stopKept := q.brakeLocked().stops.Get("acme/app")
	_, badKept := q.brakeLocked().bad.Get("acme/app")
	q.mu.Unlock()
	if stopKept || badKept {
		t.Fatalf("not evicted: stop %v, decision %v", stopKept, badKept)
	}
	if stop, known := s.mergeStop("acme/app", policy); !known || !stop.On() || stop.PR != 41 {
		t.Fatalf("after eviction: %+v %v, want the stop for #41 again", stop, known)
	}
	if m := s.savedStop("acme/app"); !m.On() {
		t.Fatalf("not kept again: %+v", m)
	}
}
