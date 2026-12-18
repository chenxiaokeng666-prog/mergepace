package route

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/github"
)

func pauseEv(kind string, at time.Time, detail string) events.Event {
	return events.Event{Repo: "acme/app", Kind: kind, At: at, Detail: detail}
}

// A repository paused for 48 hours with pull requests waiting: when they
// merge, merge_hours leaves the paused hours out, so pace doesn't halve the
// agents for that reason (#5622). A pull request outside any pause is
// unchanged, and events that can't be read leave today's number.
func TestMergeHoursLeavesPausedTimeOut(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	mergedAt := now.Add(-time.Hour)
	pr := github.PullRequest{CreatedAt: mergedAt.Add(-53 * time.Hour), MergedAt: &mergedAt} // open 53 h
	pausedFrom, pausedTo := mergedAt.Add(-52*time.Hour), mergedAt.Add(-4*time.Hour)         // paused 48 h of them
	hoursWith := func(fn func(context.Context, string, time.Time, time.Time) ([]events.Event, error)) float64 {
		f := baseFake()
		f.recent = []github.PullRequest{pr}
		r := newRouter(t, f)
		r.PauseEvents = func(ctx context.Context, repo string, from, to time.Time) ([]events.Event, error) {
			return fn(ctx, repo, from, to)
		}
		st, err := r.Status(ctx, "acme/app")
		if err != nil {
			t.Fatal(err)
		}
		return st.MergeHours
	}
	paused := func(context.Context, string, time.Time, time.Time) ([]events.Event, error) {
		return []events.Event{pauseEv(events.PausedEverything, pausedFrom, ""), pauseEv(events.ResumedEverything, pausedTo, "")}, nil
	}
	if got := hoursWith(paused); got < 4.99 || got > 5.01 {
		t.Errorf("merge_hours = %v after a 48 h pause, want 5", got)
	}
	none := func(context.Context, string, time.Time, time.Time) ([]events.Event, error) { return nil, nil }
	if got := hoursWith(none); got < 52.99 || got > 53.01 {
		t.Errorf("merge_hours = %v with no pause, want 53", got)
	}
	broken := func(context.Context, string, time.Time, time.Time) ([]events.Event, error) {
		return nil, errors.New("no database")
	}
	if got := hoursWith(broken); got < 52.99 || got > 53.01 {
		t.Errorf("merge_hours = %v when the events can't be read, want 53 (as today)", got)
	}
}

// Merging held after a bad merge for some hours with approved pull requests
// waiting: neither merge_hours nor the shown time counts those hours, and a
// hold that overlaps a pause counts once (#5623).
func TestMergeHoursLeavesHoldTimeOut(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	mergedAt := now.Add(-time.Hour)
	pr := github.PullRequest{CreatedAt: mergedAt.Add(-20 * time.Hour), MergedAt: &mergedAt} // open 20 h
	f := baseFake()
	f.recent = []github.PullRequest{pr}
	r := newRouter(t, f)
	r.PauseEvents = func(context.Context, string, time.Time, time.Time) ([]events.Event, error) {
		return []events.Event{
			pauseEv(events.MergeHoldStarted, mergedAt.Add(-18*time.Hour), "#7"),
			pauseEv(events.PausedEverything, mergedAt.Add(-10*time.Hour), ""), // inside the hold
			pauseEv(events.MergeHoldEnded, mergedAt.Add(-6*time.Hour), ""),
			pauseEv(events.ResumedEverything, mergedAt.Add(-4*time.Hour), ""),
		}, nil
	}
	st, err := r.Status(ctx, "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	// 20 h open, nothing could merge from -18 h to -4 h (14 h): 6 h count.
	if st.MergeHours < 5.99 || st.MergeHours > 6.01 {
		t.Errorf("merge_hours = %v, want 6", st.MergeHours)
	}
}

// An organization paused for 30 hours with approved pull requests waiting
// in its repository: the pace leaves those hours out of merge_hours as it
// does the repository's own pause, a pause of the repository at the same
// time counts once, and periods that can't be read leave today's number
// (#5711).
func TestMergeHoursLeavesLevelPauseOut(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	mergedAt := now.Add(-time.Hour)
	pr := github.PullRequest{CreatedAt: mergedAt.Add(-40 * time.Hour), MergedAt: &mergedAt} // open 40 h
	orgPause := events.StopPeriod{From: mergedAt.Add(-36 * time.Hour), To: mergedAt.Add(-6 * time.Hour)}
	hoursWith := func(own []events.Event, level func(context.Context, string, time.Time, time.Time) ([]events.StopPeriod, error)) float64 {
		t.Helper()
		f := baseFake()
		f.recent = []github.PullRequest{pr}
		r := newRouter(t, f)
		r.PauseEvents = func(context.Context, string, time.Time, time.Time) ([]events.Event, error) { return own, nil }
		r.LevelPauses = level
		st, err := r.Status(ctx, "acme/app")
		if err != nil {
			t.Fatal(err)
		}
		return st.MergeHours
	}
	var asked string
	paused := func(_ context.Context, repo string, from, to time.Time) ([]events.StopPeriod, error) {
		asked = repo
		if from.After(pr.CreatedAt) || to.Before(mergedAt) {
			t.Errorf("asked for %v..%v, want the pull request's time inside", from, to)
		}
		return []events.StopPeriod{orgPause}, nil
	}
	// 40 h open, the organization paused 30 h of them: 10 h count.
	if got := hoursWith(nil, paused); got < 9.99 || got > 10.01 || asked != "acme/app" {
		t.Errorf("merge_hours = %v (asked for %q) after a 30 h organization pause, want 10 for acme/app", got, asked)
	}
	// The repository's own pause from -38 h to -20 h overlaps it: paused
	// from -38 h to -6 h, 32 h, so 8 h count.
	own := []events.Event{pauseEv(events.PausedEverything, mergedAt.Add(-38*time.Hour), ""), pauseEv(events.ResumedEverything, mergedAt.Add(-20*time.Hour), "")}
	if got := hoursWith(own, paused); got < 7.99 || got > 8.01 {
		t.Errorf("merge_hours = %v with both pauses, want 8", got)
	}
	broken := func(context.Context, string, time.Time, time.Time) ([]events.StopPeriod, error) {
		return nil, errors.New("no database")
	}
	if got := hoursWith(nil, broken); got < 39.99 || got > 40.01 {
		t.Errorf("merge_hours = %v when the level pauses can't be read, want 40 (as today)", got)
	}
	if got := hoursWith(nil, nil); got < 39.99 || got > 40.01 {
		t.Errorf("merge_hours = %v without level pauses, want 40", got)
	}
}
