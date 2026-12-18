package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// AlertsGen reads how many times repo's security alerts on host were
// marked changed (BumpAlertsGen): 0 when never.
func (db *DB) AlertsGen(ctx context.Context, host, repo string) (int64, error) {
	host, repo = ciKey(host, repo)
	var gen int64
	err := db.pool.QueryRow(ctx, `SELECT gen FROM alert_marks WHERE host = $1 AND repo = $2`, host, repo).Scan(&gen)
	if err == pgx.ErrNoRows {
		return 0, nil
	}
	return gen, err
}

// BumpAlertsGen marks repo's security alerts on host changed (an alert
// webhook), at at: every server copy's kept read of them is stale from
// now (AlertsGen).
func (db *DB) BumpAlertsGen(ctx context.Context, host, repo string, at time.Time) error {
	host, repo = ciKey(host, repo)
	if repo == "" {
		return nil
	}
	_, err := db.pool.Exec(ctx, `INSERT INTO alert_marks (host, repo, gen, changed_at) VALUES ($1, $2, 1, $3)
		ON CONFLICT (repo, host) DO UPDATE SET gen = alert_marks.gen + 1, changed_at = EXCLUDED.changed_at`, host, repo, at.UTC())
	return err
}
