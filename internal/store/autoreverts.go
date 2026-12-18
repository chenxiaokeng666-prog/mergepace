package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// TakeAutoRevert takes the revert of pull request pr, merged as commit in
// the repository keyed repoKey (RepoKey), for "Undo after main breaks"
// (#5307): true when this call is the first to take it, false when this or
// another server copy took it before (the revert is open or was tried).
// The row is kept, so a restart never takes it again.
func (db *DB) TakeAutoRevert(ctx context.Context, repoKey, commit string, pr int, at time.Time) (bool, error) {
	commit = strings.ToLower(strings.TrimSpace(commit))
	if repoKey == "" || commit == "" || pr <= 0 {
		return false, errors.New("store: an auto-revert needs a repository, a commit and a pull request")
	}
	tag, err := db.pool.Exec(ctx, `INSERT INTO auto_reverts (repo_key, merge_commit, pr, at) VALUES ($1, $2, $3, $4)
		ON CONFLICT (repo_key, merge_commit) DO NOTHING`, repoKey, commit, pr, at.UTC())
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// SetAutoRevert saves revert as the pull request that reverts commit's
// merge, once TakeAutoRevert took it.
func (db *DB) SetAutoRevert(ctx context.Context, repoKey, commit string, revert int) error {
	commit = strings.ToLower(strings.TrimSpace(commit))
	_, err := db.pool.Exec(ctx, `UPDATE auto_reverts SET revert = $3 WHERE repo_key = $1 AND merge_commit = $2`,
		repoKey, commit, revert)
	return err
}

// AutoRevertOf is the saved revert of commit's merge in the repository
// keyed repoKey: the pull request undone and the revert opened for it (0
// while it is being opened or when it wasn't opened); 0 and 0 when the
// commit was never taken. The automatic revert and the button both save
// here, so a caller that needs to know which opened it reads Mergepace's
// own events too (#5308).
func (db *DB) AutoRevertOf(ctx context.Context, repoKey, commit string) (pr, revert int, err error) {
	commit = strings.ToLower(strings.TrimSpace(commit))
	if repoKey == "" || commit == "" {
		return 0, 0, errors.New("store: an auto-revert needs a repository and a commit")
	}
	err = db.pool.QueryRow(ctx, `SELECT pr, revert FROM auto_reverts WHERE repo_key = $1 AND merge_commit = $2`,
		repoKey, commit).Scan(&pr, &revert)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, 0, nil
	}
	return pr, revert, err
}
