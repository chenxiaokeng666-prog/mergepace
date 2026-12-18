package store

import (
	"context"
	"errors"
	"strings"
	"time"
)

// MergeQueuedKeep is how long a head Mergepace added to the merge queue
// stays saved, and MaxMergeQueued how many pull requests one repository
// keeps (the newest added), so a lost delivery never leaves rows forever
// (#4839).
const (
	MergeQueuedKeep = 30 * 24 * time.Hour
	MaxMergeQueued  = 500
)

// SaveMergeQueued saves that Mergepace added head of repo's pull request pr
// to the merge queue at at (#4839), replacing an earlier head's row. Saved
// again for the same head (another server copy's add), the earliest time
// stays. It drops the repository's rows older than MergeQueuedKeep and
// those beyond its newest MaxMergeQueued.
func (db *DB) SaveMergeQueued(ctx context.Context, repo string, pr int, head string, at time.Time) error {
	if repo == "" || pr <= 0 || head == "" {
		return errors.New("store: a queued head needs its repository, pull request and head")
	}
	key := strings.ToLower(repo)
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `INSERT INTO merge_queued (repo, pr, head, queued_at) VALUES ($1, $2, $3, $4)
		ON CONFLICT (repo, pr) DO UPDATE SET
			queued_at = CASE WHEN merge_queued.head = EXCLUDED.head THEN LEAST(merge_queued.queued_at, EXCLUDED.queued_at) ELSE EXCLUDED.queued_at END,
			head      = EXCLUDED.head`,
		key, pr, head, at.UTC()); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM merge_queued WHERE repo = $1 AND (queued_at < $2 OR pr IN (
		SELECT pr FROM merge_queued WHERE repo = $1 ORDER BY queued_at DESC, pr DESC OFFSET $3))`,
		key, at.Add(-MergeQueuedKeep).UTC(), MaxMergeQueued); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// MergeQueued is the head Mergepace last added to the merge queue for
// repo's pull request pr, and when; ok is false when none is saved.
func (db *DB) MergeQueued(ctx context.Context, repo string, pr int) (head string, at time.Time, ok bool, err error) {
	rows, err := db.pool.Query(ctx, `SELECT head, queued_at FROM merge_queued WHERE repo = $1 AND pr = $2`, strings.ToLower(repo), pr)
	if err != nil {
		return "", time.Time{}, false, err
	}
	defer rows.Close()
	if rows.Next() {
		if err := rows.Scan(&head, &at); err != nil {
			return "", time.Time{}, false, err
		}
		ok = true
	}
	return head, at.UTC(), ok, rows.Err()
}

// DropMergeQueued forgets the queued heads of repo's pull requests prs:
// the queue took them out, or they merged or closed.
func (db *DB) DropMergeQueued(ctx context.Context, repo string, prs []int) error {
	if len(prs) == 0 {
		return nil
	}
	ids := make([]int32, 0, len(prs))
	for _, pr := range prs {
		ids = append(ids, int32(pr))
	}
	_, err := db.pool.Exec(ctx, `DELETE FROM merge_queued WHERE repo = $1 AND pr = ANY($2)`, strings.ToLower(repo), ids)
	return err
}

// DropMergeQueuedMoved forgets repo's pull request pr's queued head unless
// it starts with head (a commit, or its first characters as a push's event
// names it): the pull request moved on to that head, which the queue
// doesn't hold.
func (db *DB) DropMergeQueuedMoved(ctx context.Context, repo string, pr int, head string) error {
	if head == "" {
		return errors.New("store: a moved pull request needs its new head")
	}
	_, err := db.pool.Exec(ctx, `DELETE FROM merge_queued WHERE repo = $1 AND pr = $2 AND left(head, length($3)) <> $3`, strings.ToLower(repo), pr, head)
	return err
}
