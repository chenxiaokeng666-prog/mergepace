package web

import (
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/replay"
)

// markViewed records that someone opened repo's Report over each of days at
// now; markWanted also marks it dirty, as a merge does. Pairs of repo, days.
func markViewed(s *Server, now time.Time, repo string, days ...int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range days {
		s.noteViewLocked(repo, d, now)
	}
}

func markWanted(s *Server, now time.Time, pairs ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dirty == nil {
		s.dirty = map[reportKey]bool{}
	}
	for i := 0; i+1 < len(pairs); i += 2 {
		repo, d := pairs[i].(string), pairs[i+1].(int)
		s.noteViewLocked(repo, d, now)
		s.dirty[keyOf(repo, d)] = true
	}
}

func staleServer(now time.Time) (*Server, *[]*job) {
	old := now.Add(-3 * refreshAge)
	var started []*job
	s := &Server{jobs: map[string]*job{
		"a": {ID: "a", Repo: "acme/app", Days: 3, Started: old, Done: true, Report: &replay.Report{}},
		"b": {ID: "b", Repo: "acme/app", Days: 7, Started: old, Done: true, Report: &replay.Report{}},
	}, Now: func() time.Time { return now }, MaxRunning: 5}
	s.runReport = func(j *job) { started = append(started, j) }
	return s, &started
}

// With no views and no merges the timer reads nothing, however long it runs.
func TestRefreshReadsNothingWithoutViewsOrMerges(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 24, 0, 0, 0, 0, time.UTC)
	s, started := staleServer(now)
	for i := 0; i < 24*12; i++ { // a day of 5-minute ticks
		now = now.Add(5 * time.Minute)
		s.RefreshReplays(0, 5)
	}
	if len(*started) != 0 {
		t.Fatalf("a day with no views and no merges started %d reads", len(*started))
	}
}

// A merge reads a Report someone opened, at most once an hour, and one
// nobody opened for 7 days is left alone.
func TestRefreshAfterMergeNeedsAView(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 24, 0, 0, 0, 0, time.UTC)
	s, started := staleServer(now)
	s.refreshAfterMerge("acme/app")
	if len(*started) != 0 {
		t.Fatalf("a merge read %d Reports nobody opened", len(*started))
	}

	markViewed(s, now, "acme/app", 7)
	s.refreshAfterMerge("acme/app")
	if len(*started) != 1 || (*started)[0].Days != 7 {
		t.Fatalf("a merge started %d reads, want the opened 7-day Report", len(*started))
	}
	// The new read is fresh: a second merge within the hour reads nothing.
	s.refreshAfterMerge("acme/app")
	if len(*started) != 1 {
		t.Fatalf("a second merge started another read (%d)", len(*started))
	}

	// 8 days later, with no further view, the merge and the timer skip it.
	now = now.Add(8 * 24 * time.Hour)
	s.refreshAfterMerge("acme/app")
	s.RefreshReplays(0, 5)
	if len(*started) != 1 {
		t.Fatalf("a Report nobody opened in 7 days was read (%d reads)", len(*started))
	}
}

// The timer reads a dirty Report that is still opened, and clears the mark.
func TestTimerReadsDirtyOnce(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 24, 0, 0, 0, 0, time.UTC)
	s, started := staleServer(now)
	markWanted(s, now, "acme/app", 3, "acme/app", 7)
	if n := s.RefreshReplays(0, 1); n != 1 {
		t.Fatalf("timer started %d reads, want 1", n)
	}
	now = now.Add(2 * refreshAge)
	if n := s.RefreshReplays(0, 5); n != 1 {
		t.Fatalf("the other dirty Report: timer started %d reads, want 1", n)
	}
	now = now.Add(2 * refreshAge)
	if n := s.RefreshReplays(0, 5); n != 0 || len(*started) != 2 {
		t.Fatalf("a clean Report was read again (%d, total %d)", n, len(*started))
	}
}

// A visit reads a stored Report over an hour old behind it, shows it at
// once, and records the view; a fresh one is not read.
func TestVisitRefreshesOldReport(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 24, 0, 0, 0, 0, time.UTC)
	s, started := staleServer(now)
	c, ok, _ := s.latestOrStart("acme/app", 7, true)
	if !ok || c.ID != "b" {
		t.Fatalf("visit shows %q (ok %v), want the stored Report b", c.ID, ok)
	}
	if len(*started) != 1 {
		t.Fatalf("visit started %d reads, want 1", len(*started))
	}
	s.latestOrStart("acme/app", 7, true)
	if len(*started) != 1 {
		t.Fatalf("a second visit read again (%d)", len(*started))
	}
	// A look without a visit (start false) reads and records nothing.
	s.latestOrStart("acme/app", 3, false)
	if len(*started) != 1 || len(s.viewed) != 1 {
		t.Fatalf("a look read %d, viewed %d", len(*started), len(s.viewed))
	}
}

// The viewed and dirty maps stay within maxTracked.
func TestTrackedMapsAreCapped(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 24, 0, 0, 0, 0, time.UTC)
	s := &Server{}
	s.mu.Lock()
	for i := 0; i < maxTracked+50; i++ {
		s.noteViewLocked("acme/r"+time.Duration(i).String(), 7, now)
	}
	n := len(s.viewed)
	s.mu.Unlock()
	if n > maxTracked {
		t.Fatalf("viewed has %d entries, cap %d", n, maxTracked)
	}
}
