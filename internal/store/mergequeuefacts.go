package store

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
)

// MergeQueueCI is whether repo's CI runs on its merge queue's event as
// saved (#4790): the answer ("yes", "no" or "unreadable", as the code
// host's adapter wrote it) and the commit it was read at; found is false
// when nothing is saved yet. Every server copy, and the same one after a
// restart, reads the same one.
func (db *DB) MergeQueueCI(ctx context.Context, repo, event string) (commit, ci string, found bool, err error) {
	err = db.pool.QueryRow(ctx, `SELECT commit_sha, ci FROM merge_queue_facts WHERE repo = $1 AND event = $2`,
		strings.ToLower(repo), event).Scan(&commit, &ci)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	return commit, ci, true, nil
}

// SaveMergeQueueCI saves the answer read at commit, replacing the one
// saved for an older head: one row per repository and event.
func (db *DB) SaveMergeQueueCI(ctx context.Context, repo, event, commit, ci string) error {
	if repo == "" || commit == "" || event == "" || ci == "" {
		return errors.New("store: a merge queue fact needs its repository, event, commit and answer")
	}
	_, err := db.pool.Exec(ctx, `INSERT INTO merge_queue_facts (repo, event, commit_sha, ci, read_at)
		VALUES ($1, $2, $3, $4, now())
		ON CONFLICT (repo, event) DO UPDATE SET commit_sha = EXCLUDED.commit_sha, ci = EXCLUDED.ci, read_at = now()`,
		strings.ToLower(repo), event, commit, ci)
	return err
}
