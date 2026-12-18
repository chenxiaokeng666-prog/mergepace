package main

import (
	"context"
	"time"

	"github.com/mergepace/mergepace/internal/store"
	"github.com/mergepace/mergepace/internal/web"
)

// taskRoundsDB keeps each task's review rounds in the database (#316), so
// every server copy and a restart count the same rounds and the same
// "Hand it out again". Until the database is connected every call fails:
// no builder is started for requested changes, next_task hands nothing out
// and nothing is handed out again (fail closed).
type taskRoundsDB struct{ conn func() *store.DB }

var _ web.TaskRoundStore = taskRoundsDB{}

func (d taskRoundsDB) db() (*store.DB, error) {
	if db := d.conn(); db != nil {
		return db, nil
	}
	return nil, errNoDB
}

func (d taskRoundsDB) RecordTaskRounds(ctx context.Context, repo string, rounds []store.TaskRound) error {
	db, err := d.db()
	if err != nil {
		return err
	}
	return db.RecordTaskRounds(ctx, repo, rounds)
}

func (d taskRoundsDB) TaskRounds(ctx context.Context, repo string, tasks []string) (map[string]store.TaskRoundState, error) {
	db, err := d.db()
	if err != nil {
		return nil, err
	}
	return db.TaskRounds(ctx, repo, tasks)
}

func (d taskRoundsDB) TasksSetAside(ctx context.Context, repo string, most, limit int) ([]store.TaskRoundState, error) {
	db, err := d.db()
	if err != nil {
		return nil, err
	}
	return db.TasksSetAside(ctx, repo, most, limit)
}

func (d taskRoundsDB) ResetTaskRounds(ctx context.Context, repo, task, by string, at time.Time) error {
	db, err := d.db()
	if err != nil {
		return err
	}
	return db.ResetTaskRounds(ctx, repo, task, by, at)
}

func (d taskRoundsDB) MarkTaskRoundsLabelled(ctx context.Context, repo, task string, at time.Time) error {
	db, err := d.db()
	if err != nil {
		return err
	}
	return db.MarkTaskRoundsLabelled(ctx, repo, task, at)
}
