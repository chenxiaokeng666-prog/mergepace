package store

import (
	"context"
	"errors"
	"strings"
	"time"
)

// TaskWait is one saved wait (#3522): add_files refused File for Task
// because the open pull request PR holds it, so the task waits for PR to
// merge or close. Repo and Task are kept in lower case.
//
// Once PR merged or closed (EndTaskWaits), the row is a reservation
// (#4977): ReservedAt says since when File is kept for Task, until a claim
// on Task takes it (EndTaskReservations). ReservedAt is zero for a wait.
type TaskWait struct {
	Repo       string
	Task       string
	PR         int
	File       string
	SavedAt    time.Time
	ReservedAt time.Time
}

// SaveTaskWait keeps that task of repo waits for pull request pr, which
// holds file, as of at (the time of the refusal). Saving the same wait
// again keeps its first file and the later time, and makes a reservation
// of it a wait again (a new refusal for the same pull request). In the same
// write it deletes repo's rows older than keep (a reservation counts from
// when it was made) and, past most, the oldest, so a repository's rows stay
// bounded even if no decision or claim ever ends them.
func (db *DB) SaveTaskWait(ctx context.Context, repo, task string, pr int, file string, at time.Time, keep time.Duration, most int) error {
	if repo == "" || task == "" || pr <= 0 || keep <= 0 || most <= 0 {
		return errors.New("store: a task wait needs a repository, a task, a pull request, how long it is kept and a cap")
	}
	repo, task = strings.ToLower(repo), strings.ToLower(task)
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `INSERT INTO task_waits (repo, task, pr, file, saved_at) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (repo, task, pr) DO UPDATE SET saved_at = GREATEST(task_waits.saved_at, EXCLUDED.saved_at), reserved_at = NULL`,
		repo, task, pr, file, at.UTC()); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM task_waits WHERE repo = $1 AND COALESCE(reserved_at, saved_at) <= $2`, repo, at.Add(-keep).UTC()); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM task_waits WHERE (repo, task, pr) IN (
			SELECT repo, task, pr FROM task_waits WHERE repo = $1
			ORDER BY saved_at DESC, task, pr OFFSET $2)`, repo, most); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// TaskWaits returns repo's saved waits and reservations, at most most of
// them, the newest saved first.
func (db *DB) TaskWaits(ctx context.Context, repo string, most int) ([]TaskWait, error) {
	rows, err := db.pool.Query(ctx, `SELECT repo, task, pr, file, saved_at, reserved_at FROM task_waits
		WHERE repo = $1 ORDER BY saved_at DESC, task, pr LIMIT $2`, strings.ToLower(repo), max(most, 0))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TaskWait
	for rows.Next() {
		var w TaskWait
		var reserved *time.Time
		if err := rows.Scan(&w.Repo, &w.Task, &w.PR, &w.File, &w.SavedAt, &reserved); err != nil {
			return nil, err
		}
		if reserved != nil {
			w.ReservedAt = *reserved
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// EndTaskWaits ends repo's waits for pull request pr saved before before:
// the pull request was seen no longer open in a list read (or an event
// carried) at before. Each wait with a file becomes a reservation made at
// before (#4977); one without a file is deleted. A wait saved after that
// read (another server copy's refusal on a newer list) is kept, and a row
// that is a reservation already keeps its first time.
func (db *DB) EndTaskWaits(ctx context.Context, repo string, pr int, before time.Time) error {
	repo, at := strings.ToLower(repo), before.UTC()
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `DELETE FROM task_waits WHERE repo = $1 AND pr = $2 AND saved_at < $3
		AND reserved_at IS NULL AND file = ''`, repo, pr, at); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE task_waits SET reserved_at = $3 WHERE repo = $1 AND pr = $2 AND saved_at < $3
		AND reserved_at IS NULL`, repo, pr, at); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// EndTaskReservations deletes repo's reservations for task of the given
// files made at or before through: the claim granted at through has those
// files now. A wait, a reservation of another file, or one made after
// through (a newer refusal another server copy saw end) is kept.
func (db *DB) EndTaskReservations(ctx context.Context, repo, task string, files []string, through time.Time) error {
	if len(files) == 0 {
		return nil
	}
	_, err := db.pool.Exec(ctx, `DELETE FROM task_waits WHERE repo = $1 AND task = $2 AND file = ANY($3)
		AND reserved_at IS NOT NULL AND reserved_at <= $4`,
		strings.ToLower(repo), strings.ToLower(task), files, through.UTC())
	return err
}
