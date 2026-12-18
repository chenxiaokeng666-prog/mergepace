package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/stats"
	"github.com/mergepace/mergepace/internal/store"
)

// #6464: the stats worker's store keeps the flow facts' daily rows in the
// database; before the database is up the save fails with the stats' own
// words, so the worker tries again on its next refresh.
func TestFlowFactsWiredToTheDatabase(t *testing.T) {
	t.Parallel()
	var db *store.DB
	w := newStatsWorker(func() *store.DB { return db }, nil, nil, nil, nil, nil)
	fs, ok := w.Store.(stats.FlowStore)
	if !ok {
		t.Fatal("the stats worker's store doesn't keep flow facts")
	}
	ctx := context.Background()
	day := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	days := []stats.FlowDay{{Repo: "acme/app", Date: day, Deploys: 2, TrainsFormed: 1,
		Folders: map[string]int{}, TrainSkipped: map[string]int{"ci": 1}}}
	if err := fs.SaveFlowDays(ctx, "acme/app", days, day.Add(time.Hour)); !errors.Is(err, errNoStatsDB) {
		t.Fatalf("save before the database is up: %v, want errNoStatsDB", err)
	}

	url := freshDB(t)
	p, _, _ := newPersister(t, url)
	db = p.db
	if err := fs.SaveFlowDays(ctx, "acme/app", days, day.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, err := p.db.FlowFactDays(ctx, []string{"acme/app"}, day, day.AddDate(0, 0, 1))
	if err != nil || len(got) != 1 || got[0].Deploys != 2 || got[0].TrainsFormed != 1 || got[0].TrainSkipped["ci"] != 1 {
		t.Fatalf("saved: %+v %v", got, err)
	}
}
