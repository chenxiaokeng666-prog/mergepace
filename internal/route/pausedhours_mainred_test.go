package route

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/github"
)

// mergeHoursFor returns the merge hours of one pull request that was open
// for openHours and merged an hour ago, given the pause-type events built
// from mergedAt.
func mergeHoursFor(t *testing.T, openHours time.Duration, evs func(mergedAt time.Time) []events.Event) float64 {
	t.Helper()
	mergedAt := now.Add(-time.Hour)
	f := baseFake()
	f.recent = []github.PullRequest{{CreatedAt: mergedAt.Add(-openHours), MergedAt: &mergedAt}}
	r := newRouter(t, f)
	r.PauseEvents = func(context.Context, string, time.Time, time.Time) ([]events.Event, error) {
		return evs(mergedAt), nil
	}
	st, err := r.Status(context.Background(), "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	return st.MergeHours
}

// A pull request opened before main went red and merged after it turned
// green counts only the hours main was green; a pause inside the red
// period counts once (#6497).
func TestMergeHoursLeavesMainRedTimeOut(t *testing.T) {
	t.Parallel()
	got := mergeHoursFor(t, 12*time.Hour, func(m time.Time) []events.Event {
		return []events.Event{
			pauseEv(events.MainRed, m.Add(-10*time.Hour), "abc"),
			pauseEv(events.PausedEverything, m.Add(-8*time.Hour), ""), // inside the red hours
			pauseEv(events.MainGreen, m.Add(-3*time.Hour), "def"),
			pauseEv(events.ResumedEverything, m.Add(-2*time.Hour), ""),
		}
	})
	// red/paused from -10 h to -2 h: 8 h out of 12.
	if got < 3.99 || got > 4.01 {
		t.Errorf("merge_hours = %v, want 4", got)
	}
}
