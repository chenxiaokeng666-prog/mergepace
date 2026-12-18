package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// ReplayJob is the Report read of one repository over one period that
// every server copy shares (#3062): the latest one. The copy that claimed
// it (ClaimReplayJob) writes it (UpdateReplayJob); every copy reads it
// (ReplayJob), so a page polled across copies sees one read.
type ReplayJob struct {
	ID       string
	Repo     string
	Days     int
	Started  time.Time
	Progress string
	// Running is true while the read goes on: its numbers, then its
	// changed files. Done is true once its numbers, or its error, are
	// there.
	Running bool
	Done    bool
	Error   string
	// Report is the report as JSON. Written: nil keeps the saved one. Read:
	// nil when there is none, or when it is the one the caller has
	// (ReplayJob's known).
	Report json.RawMessage
	// Rev grows each time Report changes.
	Rev int64
	// Heartbeat is when the reading copy last wrote the row.
	Heartbeat time.Time
	// Ended is when the numbers or the error came; zero before.
	Ended time.Time
}

// ClaimReplayJob makes j the shared read of its repository and period, so
// this copy reads it and the others show it. It takes the place of the
// saved one only when that one isn't running and started no later than
// basis (what the caller decided from; a newer read wins), or when it is
// running but its heartbeat is before staleBefore (the copy reading it
// stopped). claimed is false when another read keeps its place.
func (db *DB) ClaimReplayJob(ctx context.Context, j ReplayJob, basis, staleBefore time.Time) (claimed bool, err error) {
	if j.ID == "" || j.Repo == "" || j.Days <= 0 {
		return false, errors.New("store: a replay job needs its ID, repository and period")
	}
	var id string
	err = db.pool.QueryRow(ctx, `INSERT INTO replay_jobs (repo_key, days, id, repo, started, progress, running, done, error, report, rev, heartbeat, ended)
		VALUES ($1, $2, $3, $4, $5, $6, true, false, '', NULL, 0, $7, NULL)
		ON CONFLICT (repo_key, days) DO UPDATE SET id = EXCLUDED.id, repo = EXCLUDED.repo, started = EXCLUDED.started,
			progress = EXCLUDED.progress, running = true, done = false, error = '', report = NULL,
			rev = replay_jobs.rev + 1, heartbeat = EXCLUDED.heartbeat, ended = NULL
		WHERE (NOT replay_jobs.running AND replay_jobs.started <= $8)
			OR (replay_jobs.running AND replay_jobs.heartbeat < $9)
		RETURNING id`,
		strings.ToLower(j.Repo), j.Days, j.ID, j.Repo, j.Started, j.Progress, j.Heartbeat, basis, staleBefore).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return id == j.ID, nil
}

// UpdateReplayJob writes j's progress, state and (when j.Report isn't nil)
// report to the shared row, when j is still its read, and gives the row's
// rev after it. ours is false when another copy took the row over
// (ClaimReplayJob): then nothing changes.
func (db *DB) UpdateReplayJob(ctx context.Context, j ReplayJob) (rev int64, ours bool, err error) {
	var report any
	if j.Report != nil {
		report = []byte(j.Report)
	}
	err = db.pool.QueryRow(ctx, `UPDATE replay_jobs SET progress = $4, running = $5, done = $6, error = $7,
			report = COALESCE($8::jsonb, report), rev = rev + CASE WHEN $8::jsonb IS NULL THEN 0 ELSE 1 END,
			heartbeat = $9, ended = $10
		WHERE repo_key = $1 AND days = $2 AND id = $3
		RETURNING rev`,
		strings.ToLower(j.Repo), j.Days, j.ID, j.Progress, j.Running, j.Done, j.Error, report, j.Heartbeat, nullTime(j.Ended)).Scan(&rev)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return rev, true, nil
}

// ReplayJob reads the shared read of repo (any case) over days; found is
// false when there is none. knownID and knownRev are the read and report
// the caller has already: when they match, Report is left out (nil).
func (db *DB) ReplayJob(ctx context.Context, repo string, days int, knownID string, knownRev int64) (j ReplayJob, found bool, err error) {
	var report []byte
	var ended *time.Time
	err = db.pool.QueryRow(ctx, `SELECT id, repo, days, started, progress, running, done, error,
			CASE WHEN id = $3 AND rev = $4 THEN NULL ELSE report END, rev, heartbeat, ended
		FROM replay_jobs WHERE repo_key = $1 AND days = $2`,
		strings.ToLower(repo), days, knownID, knownRev).Scan(
		&j.ID, &j.Repo, &j.Days, &j.Started, &j.Progress, &j.Running, &j.Done, &j.Error, &report, &j.Rev, &j.Heartbeat, &ended)
	if errors.Is(err, pgx.ErrNoRows) {
		return ReplayJob{}, false, nil
	}
	if err != nil {
		return ReplayJob{}, false, err
	}
	if report != nil {
		j.Report = report
	}
	j.Started, j.Heartbeat, j.Ended = j.Started.UTC(), j.Heartbeat.UTC(), fromNull(ended)
	return j, true, nil
}

// ReplayJobKeep is how long a shared read nobody writes is kept.
const ReplayJobKeep = 30 * 24 * time.Hour

// DeleteOldReplayJobs deletes the shared reads last written before
// before (a running one that old belongs to a copy that stopped), and says
// how many went. A finished read is kept in replays too (SaveReplays).
func (db *DB) DeleteOldReplayJobs(ctx context.Context, before time.Time) (int64, error) {
	tag, err := db.pool.Exec(ctx, `DELETE FROM replay_jobs WHERE heartbeat < $1`, before)
	if err != nil {
		return 0, err
	}
	lists, err := db.pool.Exec(ctx, `DELETE FROM replay_lists WHERE saved < $1`, before)
	if err != nil {
		return tag.RowsAffected(), err
	}
	return tag.RowsAffected() + lists.RowsAffected(), nil
}
