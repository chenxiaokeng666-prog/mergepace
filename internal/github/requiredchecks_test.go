package github

import (
	"testing"
	"time"
)

// stoppedSince dates a stop from the oldest stopped run that still counts,
// and from nothing when one has no end time (#6661).
func TestStoppedSince(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 18, 8, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Hour)
	for _, tc := range []struct {
		name    string
		stopped map[string]time.Time
		green   map[string]time.Time
		want    bool
		since   time.Time
	}{
		{"none", nil, nil, false, time.Time{}},
		{"one", map[string]time.Time{"a": t1}, nil, true, t1},
		{"oldest counts", map[string]time.Time{"a": t1, "b": t0}, nil, true, t0},
		{"green status outweighs the older", map[string]time.Time{"a": t1, "b": t0}, map[string]time.Time{"b": t1}, true, t1},
		{"all outweighed", map[string]time.Time{"b": t0}, map[string]time.Time{"b": t1}, false, time.Time{}},
		{"unknown end fails closed", map[string]time.Time{"a": t1, "b": {}}, map[string]time.Time{"b": t1}, true, time.Time{}},
	} {
		got, since := stoppedSince(tc.stopped, tc.green)
		if got != tc.want || !since.Equal(tc.since) {
			t.Errorf("%s: got %v since %v, want %v since %v", tc.name, got, since, tc.want, tc.since)
		}
	}
}
