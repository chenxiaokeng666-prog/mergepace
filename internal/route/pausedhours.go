package route

import (
	"context"
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

// mergeHoursOf is the median hours the merged pull requests took, leaving
// out the time repo was paused (its own pause, or its organization's or
// project's) held after a bad merge, or while main's tests were failing and only the
// fix could merge (#5622, #5623, #5711, #6497). Without
// PauseEvents and LevelPauses, or when they can't be read, nothing is left
// out for that source.
func (r *Router) mergeHoursOf(ctx context.Context, repo string, opened, merged []time.Time, now time.Time) []float64 {
	var ps []events.StopPeriod
	if len(opened) > 0 {
		from := opened[0]
		for _, o := range opened {
			if o.Before(from) {
				from = o
			}
		}
		if r.PauseEvents != nil {
			if evs, err := r.PauseEvents(ctx, repo, from, now); err == nil {
				ps = events.StopPeriods(evs, now)
			}
		}
		if r.LevelPauses != nil {
			if lps, err := r.LevelPauses(ctx, repo, from, now); err == nil && len(lps) > 0 {
				// A level's pause that overlaps the repository's own
				// counts once.
				ps = events.JoinPeriods(append(ps, lps...))
			}
		}
	}
	hours := make([]float64, len(opened))
	for i := range opened {
		hours[i] = events.Unstopped(ps, opened[i], merged[i]).Hours()
	}
	return hours
}
