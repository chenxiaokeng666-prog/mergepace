package store

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// One "changed" channel tells every server copy that something it keeps
// in memory changed in the database (#3510), so copies read it when told
// and the timers that used to poll are only a slow backstop. It rides the
// LISTEN connection a copy already keeps (Listen).

// ChangedChannel is the channel NotifyChanged notifies and copies listen
// on; the payload says what changed (the Changed* kinds).
const ChangedChannel = "changed"

// What changed, as the payload of ChangedChannel.
const (
	// ChangedRepoIDs: repository names or IDs were dropped (RepoIDDrops).
	ChangedRepoIDs = "repo-ids"
	// ChangedSettings: the settings version moved.
	ChangedSettings = "settings"
)

// notifyChangedTx queues the notice of kind in tx; it is delivered when tx
// commits, so no copy hears of a change it can't read yet.
func notifyChangedTx(ctx context.Context, tx pgx.Tx, kind string) error {
	_, err := tx.Exec(ctx, `SELECT pg_notify($1, $2)`, ChangedChannel, kind)
	return err
}

// NotifyChanged tells every copy listening that kind changed. A notice
// that is lost is made up by the copies' backstop reads.
func (db *DB) NotifyChanged(ctx context.Context, kind string) error {
	_, err := db.pool.Exec(ctx, `SELECT pg_notify($1, $2)`, ChangedChannel, kind)
	return err
}
