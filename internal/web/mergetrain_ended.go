package web

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/mergepace/mergepace/internal/store"
)

// MergeTrainHistory is the ended trains of a repository, read from the
// saved ones (store.DB's, #5872). The MergeTrainStore reads it when it has
// this method; without it Report shows no train line and Pace keeps the
// merge ceiling it has.
type MergeTrainHistory interface {
	EndedMergeTrains(ctx context.Context, repo string, since time.Time) ([]store.EndedMergeTrain, error)
}

// trainHistoryFor is repo's trains that ended since since, saved ones only.
func (s *Server) trainHistoryFor(ctx context.Context, repo string, since time.Time) ([]store.EndedMergeTrain, bool, error) {
	h, ok := s.trainStore().(MergeTrainHistory)
	if !ok {
		return nil, false, nil
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), trainSavedFor)
	defer cancel()
	got, err := h.EndedMergeTrains(rctx, repo, since)
	return got, true, err
}

// trainRuns is what ended trains came to: how many ran, how many pull
// requests they merged (a train that ended landed merged all of its), and
// how many CI runs that saved (a pull request merged on its own would have
// had one of its own).
type trainRuns struct {
	Runs, Merged, Saved int
	// Minutes is the median minutes a landed train ran, 0 when none did.
	Minutes float64
}

// trainRunsOf counts ended.
func trainRunsOf(ended []store.EndedMergeTrain) trainRuns {
	var r trainRuns
	var mins []float64
	for _, t := range ended {
		r.Runs++
		if t.Why != store.MergeTrainLanded {
			continue
		}
		r.Merged += t.Pulls
		if d := t.Ended.Sub(t.Started); d > 0 {
			mins = append(mins, d.Minutes())
		}
	}
	r.Saved = max(0, r.Merged-r.Runs)
	if len(mins) > 0 {
		slices.Sort(mins)
		n := len(mins)
		r.Minutes = mins[n/2]
		if n%2 == 0 {
			r.Minutes = (mins[n/2-1] + mins[n/2]) / 2
		}
	}
	return r
}

// reportTrains is Report's "CI runs saved by trains" (#5872): pull
// requests merged by trains minus train runs.
type reportTrains struct {
	Runs, Merged, Saved int
	// Hint is the fold's summary: "12 saved".
	Hint string
}

// reportTrainsFor is the trains that ended in [from, to] (UTC days), nil
// when none did or they can't be read.
func (s *Server) reportTrainsFor(ctx context.Context, repo string, from, to time.Time) *reportTrains {
	ended, ok, err := s.trainHistoryFor(ctx, repo, from)
	if err != nil {
		s.Log.Warn("report trains", "repo", repo, "err", err)
		return nil
	}
	if !ok {
		return nil
	}
	end := to.AddDate(0, 0, 1)
	ended = slices.DeleteFunc(slices.Clone(ended), func(t store.EndedMergeTrain) bool { return !t.Ended.Before(end) })
	r := trainRunsOf(ended)
	if r.Runs == 0 {
		return nil
	}
	hint := "none saved"
	if r.Saved > 0 {
		hint = fmt.Sprintf("%d saved", r.Saved)
	}
	return &reportTrains{Runs: r.Runs, Merged: r.Merged, Saved: r.Saved, Hint: hint}
}
