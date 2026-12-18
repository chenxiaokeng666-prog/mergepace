package main

import (
	"context"
	"time"

	"github.com/mergepace/mergepace/internal/stats"
)

// The flow facts' daily rows (#6464) are saved by the stats worker with
// the other stats rows (stats.FlowStore): its store is the persister's
// database. Until the database is connected the save fails with the stats'
// own words, and the worker tries again on its next refresh.

var _ stats.FlowStore = statsDB{}

func (s statsDB) SaveFlowDays(ctx context.Context, repo string, days []stats.FlowDay, now time.Time) error {
	db, err := s.get()
	if err != nil {
		return err
	}
	return db.SaveFlowDays(ctx, repo, days, now)
}
