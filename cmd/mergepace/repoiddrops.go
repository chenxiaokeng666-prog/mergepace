package main

import (
	"context"
	"time"

	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/store"
)

// repoIDDropsDB is the repository names and IDs dropped by webhooks, in the
// database, for one code host (github.RepoIDDropStore, #3163), so every
// server copy forgets what a webhook to one of them said to. Until the
// database is connected every call fails: a webhook that drops IDs asks to
// be sent again, and kept IDs are trusted only for github.UnsharedTTL
// (fail closed).
type repoIDDropsDB struct {
	conn func() *store.DB
	host string
}

var _ github.RepoIDDropStore = repoIDDropsDB{}

func (d repoIDDropsDB) AddRepoIDDrops(ctx context.Context, drops []github.RepoIDDrop) error {
	db := d.conn()
	if db == nil {
		return errNoDB
	}
	rows := make([]store.RepoIDDrop, len(drops))
	for i, x := range drops {
		rows[i] = store.RepoIDDrop{Name: x.Name, ID: x.ID, At: x.At}
	}
	return db.AddRepoIDDrops(ctx, d.host, rows)
}

func (d repoIDDropsDB) RepoIDDropsSince(ctx context.Context, since time.Time, afterSeq int64, max int) ([]github.RepoIDDrop, error) {
	db := d.conn()
	if db == nil {
		return nil, errNoDB
	}
	rows, err := db.RepoIDDropsSince(ctx, d.host, since, afterSeq, max)
	if err != nil {
		return nil, err
	}
	out := make([]github.RepoIDDrop, len(rows))
	for i, r := range rows {
		out[i] = github.RepoIDDrop{Seq: r.Seq, Name: r.Name, ID: r.ID, At: r.At}
	}
	return out, nil
}

func (d repoIDDropsDB) DeleteRepoIDDropsBefore(ctx context.Context, before time.Time) error {
	db := d.conn()
	if db == nil {
		return errNoDB
	}
	return db.DeleteRepoIDDropsBefore(ctx, before)
}
