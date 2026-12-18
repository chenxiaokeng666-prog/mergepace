package web

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/store"
)

// histTrains is memTrains that also keeps the ended trains it is given.
type histTrains struct {
	*memTrains
	ended []store.EndedMergeTrain
}

func (h histTrains) EndedMergeTrains(_ context.Context, _ string, since time.Time) ([]store.EndedMergeTrain, error) {
	var out []store.EndedMergeTrain
	for _, t := range h.ended {
		if !t.Ended.Before(since) {
			out = append(out, t)
		}
	}
	return out, nil
}

func endedTrain(n int, why string, pulls int, ended time.Time, mins int) store.EndedMergeTrain {
	return store.EndedMergeTrain{Number: n, Why: why, Pulls: pulls, Ended: ended, Started: ended.Add(-time.Duration(mins) * time.Minute)}
}

func TestTrainRunsOf(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	got := trainRunsOf([]store.EndedMergeTrain{
		endedTrain(1, store.MergeTrainLanded, 6, at, 10),
		endedTrain(2, "red", 4, at, 30), // merged nothing
		endedTrain(3, store.MergeTrainLanded, 3, at, 20),
	})
	// 9 merged in 3 runs: 6 runs saved; the median of 10 and 20 minutes.
	if got.Runs != 3 || got.Merged != 9 || got.Saved != 6 || got.Minutes != 15 {
		t.Errorf("%+v", got)
	}
	// Never below zero: a train that merged less than the runs it took.
	if got := trainRunsOf([]store.EndedMergeTrain{endedTrain(1, "red", 2, at, 5), endedTrain(2, "red", 2, at, 5)}); got.Saved != 0 || got.Minutes != 0 {
		t.Errorf("red only: %+v", got)
	}
}

// Report counts the CI runs trains saved in its period, and says nothing
// when no train ended in it or the store can't tell.
func TestReportTrainsSaved(t *testing.T) {
	t.Parallel()
	app, _, mem, _ := trainSite(t)
	now := app.Now()
	from, to := now.AddDate(0, 0, -6), now
	if got := app.reportTrainsFor(context.Background(), "acme/app", from, to); got != nil {
		t.Fatalf("a store without history: %+v", got)
	}
	app.train().store = histTrains{memTrains: mem, ended: []store.EndedMergeTrain{
		endedTrain(1, store.MergeTrainLanded, 5, now.Add(-time.Hour), 10),
		endedTrain(2, "red", 5, now.Add(-2*time.Hour), 10),
		endedTrain(3, store.MergeTrainLanded, 4, now.AddDate(0, 0, -30), 10), // before the period
	}}
	got := app.reportTrainsFor(context.Background(), "acme/app", from, to)
	if got == nil || got.Runs != 2 || got.Merged != 5 || got.Saved != 3 || got.Hint != "3 saved" {
		t.Fatalf("report trains %+v", got)
	}
	app.train().store = histTrains{memTrains: mem}
	if got := app.reportTrainsFor(context.Background(), "acme/app", from, to); got != nil {
		t.Errorf("no train ended: %+v", got)
	}
}

// The merge ceiling reads merge.train_size and the median minutes of the
// landed trains, only while trains run.
func TestPaceTrains(t *testing.T) {
	t.Parallel()
	app, ops, mem, _ := trainSite(t)
	now := app.Now()
	app.train().store = histTrains{memTrains: mem, ended: []store.EndedMergeTrain{
		endedTrain(1, store.MergeTrainLanded, 6, now.Add(-time.Hour), 12),
	}}
	if size, mins := app.PaceTrains(context.Background(), "acme/app"); size != 6 || mins != 12 {
		t.Errorf("trains on: %d, %v, want 6 and 12", size, mins)
	}
	ops.on = false
	if size, mins := app.PaceTrains(context.Background(), "acme/app"); size != 0 || mins != 0 {
		t.Errorf("trains off: %d, %v, want none", size, mins)
	}
}
