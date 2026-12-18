package store

import (
	"context"
	"errors"
	"strings"
	"time"
)

// MaxMergeHolds bounds the repositories with a saved merge hold
// (merge_holds): a hold past it holds every repository (MergeHoldAll)
// rather than forget one.
const MaxMergeHolds = 5000

// MergeHoldAll is the repository key of a hold on every repository.
const MergeHoldAll = "*"

// NoteMergeHold saves that a delivery for repo was dropped at at, so every
// server copy, and the same one after a restart, holds repo's merges
// (MergeHold, #3378). Holds that began before expired are deleted first.
// A newer hold already saved is kept. When MaxMergeHolds repositories are
// held already, every repository is held instead (fail closed). repo
// MergeHoldAll holds every repository.
func (db *DB) NoteMergeHold(ctx context.Context, repo string, at, expired time.Time) error {
	if repo == "" {
		return errors.New("store: a merge hold needs a repository")
	}
	key := strings.ToLower(repo)
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `DELETE FROM merge_holds WHERE held_at <= $1`, expired.UTC()); err != nil {
		return err
	}
	if key != MergeHoldAll {
		var full bool
		if err := tx.QueryRow(ctx, `SELECT NOT EXISTS (SELECT 1 FROM merge_holds WHERE repo_key = $1)
			AND (SELECT count(*) FROM merge_holds) >= $2`, key, MaxMergeHolds).Scan(&full); err != nil {
			return err
		}
		if full {
			key = MergeHoldAll
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO merge_holds (repo_key, held_at) VALUES ($1, $2)
		ON CONFLICT (repo_key) DO UPDATE SET held_at = GREATEST(merge_holds.held_at, EXCLUDED.held_at)`,
		key, at.UTC()); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// MergeHold returns when the newest saved hold on repo (its own, or one on
// every repository) began, if it began after expired; the zero time if
// none did.
func (db *DB) MergeHold(ctx context.Context, repo string, expired time.Time) (time.Time, error) {
	var at *time.Time
	if err := db.pool.QueryRow(ctx, `SELECT max(held_at) FROM merge_holds
		WHERE repo_key IN ($1, $2) AND held_at > $3`, strings.ToLower(repo), MergeHoldAll, expired.UTC()).Scan(&at); err != nil {
		return time.Time{}, err
	}
	if at == nil {
		return time.Time{}, nil
	}
	return *at, nil
}
