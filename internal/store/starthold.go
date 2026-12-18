package store

import (
	"context"
	"errors"
	"strings"
	"time"
)

// Tasks held for builder starts on their way (#5876; route's
// StartHoldStore): saved, so a restart or another server copy hands the
// held task to its start and to no one else.

// maxStartHolds bounds the holds kept per repository: past it the oldest
// go first. A hold lasts minutes, so only a burst of starts reaches it.
const maxStartHolds = 1000

// startHoldsLock serializes the saves of one repository's holds, so two
// server copies never hold one task for two starts.
const startHoldsLock = `SELECT pg_advisory_xact_lock(hashtextextended('start_holds:' || $1, 0))`

// StartHold is one task held for one start until Until.
type StartHold struct {
	Start, Task string
	Until       time.Time
}

// SaveStartHold saves that h.Task is held for start h.Start in repo until
// h.Until, unless a hold live at now (until after it) already has that task
// or that start: ok is false then and nothing changes. Holds no longer
// live are deleted.
func (db *DB) SaveStartHold(ctx context.Context, repo string, h StartHold, now time.Time) (ok bool, err error) {
	if repo == "" || h.Start == "" || h.Task == "" || h.Until.IsZero() {
		return false, errors.New("store: a start hold needs a repository, a start, a task and when it ends")
	}
	repo, start := strings.ToLower(repo), strings.ToLower(h.Start)
	now = now.UTC()
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, startHoldsLock, repo); err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM start_holds WHERE repo = $1 AND held_until <= $2`, repo, now); err != nil {
		return false, err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO start_holds (repo, start_id, task, held_until, held_at)
		SELECT $1, $2, $3, $4, $5
		WHERE NOT EXISTS (SELECT 1 FROM start_holds WHERE repo = $1 AND (start_id = $2 OR task = $3))`,
		repo, start, h.Task, h.Until.UTC(), now)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}
	if _, err := tx.Exec(ctx, `DELETE FROM start_holds WHERE repo = $1 AND start_id IN (
			SELECT start_id FROM start_holds WHERE repo = $1 ORDER BY held_at DESC, start_id OFFSET $2)`,
		repo, maxStartHolds); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

// StartHolds reads repo's holds live at now (until after it), the newest
// first.
func (db *DB) StartHolds(ctx context.Context, repo string, now time.Time) ([]StartHold, error) {
	rows, err := db.pool.Query(ctx, `SELECT start_id, task, held_until FROM start_holds
		WHERE repo = $1 AND held_until > $2 ORDER BY held_at DESC, start_id LIMIT $3`,
		strings.ToLower(repo), now.UTC(), maxStartHolds)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StartHold
	for rows.Next() {
		var h StartHold
		if err := rows.Scan(&h.Start, &h.Task, &h.Until); err != nil {
			return nil, err
		}
		h.Until = h.Until.UTC()
		out = append(out, h)
	}
	return out, rows.Err()
}

// EndStartHold ends start's hold in repo (its run asked for its task);
// none is fine.
func (db *DB) EndStartHold(ctx context.Context, repo, start string) error {
	if repo == "" || start == "" {
		return errors.New("store: ending a start hold needs a repository and a start")
	}
	_, err := db.pool.Exec(ctx, `DELETE FROM start_holds WHERE repo = $1 AND start_id = $2`,
		strings.ToLower(repo), strings.ToLower(start))
	return err
}
