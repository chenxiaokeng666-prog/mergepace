package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// The Report's kept list of pull requests per repository (#3452), so a new
// server copy doesn't read every pull request and its changed files again.
// data is opaque here (replay.Cache.Export).

// maxReplayListBytes bounds a saved list.
const maxReplayListBytes = 16 << 20

// SaveReplayList keeps repo's list, replacing the one saved before.
func (db *DB) SaveReplayList(ctx context.Context, repo string, data []byte, at time.Time) error {
	if repo == "" || len(data) == 0 {
		return errors.New("store: a replay list needs its repository and data")
	}
	if len(data) > maxReplayListBytes {
		return errors.New("store: replay list too large to keep")
	}
	_, err := db.pool.Exec(ctx, `INSERT INTO replay_lists (repo_key, data, saved) VALUES ($1, $2, $3)
		ON CONFLICT (repo_key) DO UPDATE SET data = EXCLUDED.data, saved = EXCLUDED.saved`,
		strings.ToLower(repo), data, at)
	return err
}

// ReplayList is repo's saved list; found is false when none is saved.
func (db *DB) ReplayList(ctx context.Context, repo string) (data []byte, found bool, err error) {
	err = db.pool.QueryRow(ctx, `SELECT data FROM replay_lists WHERE repo_key = $1`, strings.ToLower(repo)).Scan(&data)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return data, true, nil
}
