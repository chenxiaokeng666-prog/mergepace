package web

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/stats"
	"github.com/mergepace/mergepace/internal/store"
)

type mergedPullsStore struct {
	UsageStore
	StatsStore
	rows []store.StatsPull
}

func (m mergedPullsStore) StatsPulls(context.Context, []string, time.Time, time.Time) ([]store.StatsPull, error) {
	return m.rows, nil
}

func TestMergedPullsConvertsRows(t *testing.T) {
	t.Parallel()

	end := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	st := mergedPullsStore{rows: []store.StatsPull{{Repo: "acme/app", PR: 7, Outcome: stats.OutcomeMerged, Ended: end,
		Parts: map[string]store.StatsPart{
			stats.PartTests:   {Seconds: 600, Starts: 2},
			stats.PartWorking: {Seconds: 3600, Starts: 1},
		}}}}
	got, err := MergedPulls(func() UsageStore { return st })(context.Background(), "acme/app", end.Add(-time.Hour), end.Add(time.Hour))
	if err != nil || len(got) != 1 {
		t.Fatalf("rows %+v, err %v, want one row", got, err)
	}
	p := got[0]
	if p.PR != 7 || p.Outcome != stats.OutcomeMerged || p.Seconds[stats.PartTests] != 600 || p.Started[stats.PartTests] != 2 || p.Seconds[stats.PartWorking] != 3600 {
		t.Fatalf("pull %+v, want PR 7 merged with tests 600 s in 2 runs and 3600 s working", p)
	}
}

func TestMergedPullsWithoutDatabase(t *testing.T) {
	t.Parallel()

	_, err := MergedPulls(func() UsageStore { return nil })(context.Background(), "acme/app", time.Time{}, time.Time{})
	if err != ErrNoDatabase {
		t.Fatalf("err %v, want ErrNoDatabase", err)
	}
}
