package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// AppEvents is which events the code host sends the app appID, as saved
// (#4791), and the page where they are changed ("" none); found is false
// when nothing is saved. Every server copy, and the same one after a
// restart, reads the same row.
func (db *DB) AppEvents(ctx context.Context, appID int64) (events []string, settings string, found bool, err error) {
	err = db.pool.QueryRow(ctx, `SELECT events, settings FROM app_events WHERE app_id = $1`, appID).Scan(&events, &settings)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", false, nil
	}
	if err != nil {
		return nil, "", false, err
	}
	return events, settings, true, nil
}

// SaveAppEvents saves the events read for appID, replacing the row saved
// before.
func (db *DB) SaveAppEvents(ctx context.Context, appID int64, events []string, settings string) error {
	if appID <= 0 {
		return errors.New("store: app events need the app's ID")
	}
	if events == nil {
		events = []string{}
	}
	_, err := db.pool.Exec(ctx, `INSERT INTO app_events (app_id, events, settings, read_at)
		VALUES ($1, $2, $3, now())
		ON CONFLICT (app_id) DO UPDATE SET events = EXCLUDED.events, settings = EXCLUDED.settings, read_at = now()`,
		appID, events, settings)
	return err
}

// DropAppEvents forgets what was saved for appID, so it reads as not
// known (a read that failed).
func (db *DB) DropAppEvents(ctx context.Context, appID int64) error {
	_, err := db.pool.Exec(ctx, `DELETE FROM app_events WHERE app_id = $1`, appID)
	return err
}
