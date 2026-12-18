package web

import (
	"testing"
	"time"
)

// With the red times full of one organization's repositories, another
// organization's "red since" time stays the same (#3508).
func TestRedTrackerEvictsPerOrganization(t *testing.T) {
	t.Parallel()
	r := newRedTracker(3)
	t0 := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	r.since("acme/app", true, t0)
	r.since("big/one", true, t0)
	r.since("big/two", true, t0)
	r.since("Big/Three", true, t0.Add(time.Hour))
	if got := r.since("acme/app", true, t0.Add(2*time.Hour)); !got.Equal(t0) {
		t.Fatalf("another organization's red time = %v, want %v", got, t0)
	}
	if got := r.since("big/one", true, t0.Add(3*time.Hour)); !got.Equal(t0.Add(3 * time.Hour)) {
		t.Fatalf("the busiest organization's oldest was kept: %v", got)
	}
}
