package store

import (
	"context"
	"errors"
	"strings"
	"time"
)

// maxTaskAllows bounds the allows kept per repository (task_allows): past
// it the oldest go first. A task allowed long ago and still not done is
// then held again, which only asks a person once more.
const maxTaskAllows = 1000

// maxAllowsRead bounds the tasks one TaskAllows call asks about.
const maxAllowsRead = 1000

// AllowTask saves that by, a signed-in person with write access, allowed
// task in repo for the Paths line whose route.PathsKey is pathsKey, at at
// (#2649). Allowing again replaces the earlier allow. Every server copy,
// and the same one after a restart, reads it (TaskAllows). The caller
// checks the person's access; this only stores.
func (db *DB) AllowTask(ctx context.Context, repo, task, pathsKey, by string, at time.Time) error {
	if repo == "" || task == "" || pathsKey == "" {
		return errors.New("store: an allow needs a repository, a task and its paths")
	}
	repo = strings.ToLower(repo)
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `INSERT INTO task_allows (repo, task, paths_key, allowed_by, allowed_at)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (repo, task) DO UPDATE SET paths_key = EXCLUDED.paths_key,
			allowed_by = EXCLUDED.allowed_by, allowed_at = EXCLUDED.allowed_at`,
		repo, task, pathsKey, by, at.UTC()); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM task_allows WHERE repo = $1 AND task IN (
			SELECT task FROM task_allows WHERE repo = $1 ORDER BY allowed_at DESC, task OFFSET $2)`,
		repo, maxTaskAllows); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// TaskAllows returns, for those of tasks (refs such as "#12") a person
// allowed in repo, the paths key each was allowed for (AllowTask). At most
// maxAllowsRead tasks are asked about; the rest count as not allowed.
func (db *DB) TaskAllows(ctx context.Context, repo string, tasks []string) (map[string]string, error) {
	if len(tasks) > maxAllowsRead {
		tasks = tasks[:maxAllowsRead]
	}
	out := map[string]string{}
	if len(tasks) == 0 {
		return out, nil
	}
	rows, err := db.pool.Query(ctx, `SELECT task, paths_key FROM task_allows WHERE repo = $1 AND task = ANY($2::text[])`,
		strings.ToLower(repo), tasks)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var task, key string
		if err := rows.Scan(&task, &key); err != nil {
			return nil, err
		}
		out[task] = key
	}
	return out, rows.Err()
}
