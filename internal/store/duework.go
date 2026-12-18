package store

// Due background work (#4898; the scheduler is internal/duework): one row
// per (job, repository) in due_work, with when it last ran, when it is
// next due and a short lease, so a restart resumes from the saved rows
// and two server copies never run the same pair at once. Each change is
// one statement that checks the state it starts from.

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// MaxDueWorkRead caps the rows one DueWork call reads.
const MaxDueWorkRead = 500

// maxDueWorkRepos caps the repositories one SyncDueWork call takes.
const maxDueWorkRepos = 100_000

// DuePair is one saved (job, repository) of due_work. Repo is lower case,
// "" for a server-wide job. Next is zero while nothing is due until the
// pair is woken (WakeDueWork); LastRun is zero before its first run.
type DuePair struct {
	Job       string
	Repo      string
	Next      time.Time
	LastRun   time.Time
	Failures  int
	Holder    string
	HeldUntil time.Time
}

// SyncDueWork makes job's rows match repos: a repository without a row
// gets one, due at now; a row whose repository isn't in repos any more
// (it is gone, or the job no longer runs for it) is dropped. It returns
// how many rows were added and dropped.
func (db *DB) SyncDueWork(ctx context.Context, job string, repos []string, now time.Time) (added, dropped int64, err error) {
	if job == "" {
		return 0, 0, errors.New("due work: a job needs a name")
	}
	if len(repos) > maxDueWorkRepos {
		return 0, 0, errors.New("due work: too many repositories for one job")
	}
	keys := dueRepoKeys(repos)
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `DELETE FROM due_work WHERE job = $1 AND NOT (repo = ANY($2))`, job, keys)
	if err != nil {
		return 0, 0, err
	}
	dropped = tag.RowsAffected()
	tag, err = tx.Exec(ctx, `INSERT INTO due_work (job, repo, next_due)
		SELECT $1, r, $3 FROM unnest($2::text[]) AS r
		ON CONFLICT (repo, job) DO NOTHING`, job, keys, now)
	if err != nil {
		return 0, 0, err
	}
	added = tag.RowsAffected()
	return added, dropped, tx.Commit(ctx)
}

// dueRepoKeys is repos lower-cased, trimmed and without repeats.
func dueRepoKeys(repos []string) []string {
	keys := make([]string, 0, len(repos))
	seen := make(map[string]bool, len(repos))
	for _, r := range repos {
		k := strings.ToLower(strings.TrimSpace(r))
		if !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	return keys
}

// WakeDueWork makes job due for repo by at: an event says the repository
// has work. Only a pair that has a row (SyncDueWork made it) is woken: a
// repository the job doesn't run for gets no row, since the job's next
// sync would drop it after it had run once. A pair due later (or not due
// at all) is brought forward to at. A pair backing off after a failure
// keeps its back-off, so events never make a failing job run more often.
//
// A wake while the pair runs (its lease hasn't ended by at) is kept for
// after the run: TakeDueWork set next_due to the lease's end, so the wake
// leaves next_due before it, and DoneDueWork keeps it when the run worked
// (a run that fails backs off as usual).
func (db *DB) WakeDueWork(ctx context.Context, job, repo string, at time.Time) error {
	if job == "" {
		return errors.New("due work: a job needs a name")
	}
	_, err := db.pool.Exec(ctx, `UPDATE due_work SET next_due = LEAST(next_due, $3)
		WHERE job = $1 AND repo = $2
		AND (failures = 0 OR (holder <> '' AND held_until > $3))`,
		job, dueRepoKey(repo), at)
	return err
}

func dueRepoKey(repo string) string { return strings.ToLower(strings.TrimSpace(repo)) }

// DueWork lists at most n pairs of jobs due by now and not leased to
// anyone (or their lease ended), the one due longest first. n is capped
// at MaxDueWorkRead.
func (db *DB) DueWork(ctx context.Context, jobs []string, now time.Time, n int) ([]DuePair, error) {
	if len(jobs) == 0 || n <= 0 {
		return nil, nil
	}
	n = min(n, MaxDueWorkRead)
	rows, err := db.pool.Query(ctx, `SELECT `+duePairColumns+` FROM due_work
		WHERE job = ANY($1) AND next_due <= $2 AND (held_until IS NULL OR held_until <= $2)
		ORDER BY next_due, job, repo LIMIT $3`, jobs, now, n)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanDuePair)
}

// DuePairOf is the saved row of job and repo; ok is false when there is
// none.
func (db *DB) DuePairOf(ctx context.Context, job, repo string) (p DuePair, ok bool, err error) {
	rows, err := db.pool.Query(ctx, `SELECT `+duePairColumns+` FROM due_work WHERE job = $1 AND repo = $2`, job, dueRepoKey(repo))
	if err != nil {
		return DuePair{}, false, err
	}
	p, err = pgx.CollectExactlyOneRow(rows, scanDuePair)
	if errors.Is(err, pgx.ErrNoRows) {
		return DuePair{}, false, nil
	}
	return p, err == nil, err
}

const duePairColumns = `job, repo, next_due, last_run, failures, holder, held_until`

func scanDuePair(row pgx.CollectableRow) (DuePair, error) {
	var p DuePair
	var next, last, held *time.Time
	if err := row.Scan(&p.Job, &p.Repo, &next, &last, &p.Failures, &p.Holder, &held); err != nil {
		return DuePair{}, err
	}
	if next != nil {
		p.Next = *next
	}
	if last != nil {
		p.LastRun = *last
	}
	if held != nil {
		p.HeldUntil = *held
	}
	return p, nil
}

// TakeDueWork leases job's pair for repo to holder until until, if it is
// due by now and nobody else holds it (or their lease ended by now). ok is
// false when it isn't due, is leased to someone else, or has no row: then
// the caller must not run it. Only one of two copies asking at once gets
// it. failures is the pair's failures in a row as saved when the lease was
// taken (not as an earlier DueWork read them: another copy may have failed
// it since). The pair's next_due becomes until, so a copy that stops
// mid-run leaves it due once the lease ends, and a wake during the run
// shows as a next_due before held_until (see DoneDueWork).
func (db *DB) TakeDueWork(ctx context.Context, job, repo, holder string, now, until time.Time) (ok bool, failures int, err error) {
	if holder == "" {
		return false, 0, errors.New("due work: a lease needs a holder")
	}
	if !until.After(now) {
		return false, 0, errors.New("due work: a lease must end after it starts")
	}
	rows, err := db.pool.Query(ctx, `UPDATE due_work SET holder = $3, held_until = $5, next_due = $5
		WHERE job = $1 AND repo = $2 AND next_due <= $4 AND (held_until IS NULL OR held_until <= $4)
		RETURNING failures`,
		job, dueRepoKey(repo), holder, now, until)
	if err != nil {
		return false, 0, err
	}
	failures, err = pgx.CollectExactlyOneRow(rows, pgx.RowTo[int])
	if errors.Is(err, pgx.ErrNoRows) {
		return false, 0, nil
	}
	return err == nil, failures, err
}

// DoneDueWork saves holder's run of job's pair for repo: when it ran, when
// it is next due (zero: not until it is woken) and the failures in a row,
// and lets the lease go. A run that worked (failures 0) and was woken
// while it ran (WakeDueWork) keeps the earlier of the wake and next, so
// the event's work isn't lost; a run that failed is due at next, its
// back-off. ok is false, and nothing changes, when holder doesn't hold the
// lease any more (it ended and another copy took it, or the row was
// dropped): the other copy's run is the one saved.
func (db *DB) DoneDueWork(ctx context.Context, job, repo, holder string, ran, next time.Time, failures int) (bool, error) {
	if holder == "" {
		return false, errors.New("due work: a lease needs a holder")
	}
	var nextArg *time.Time
	if !next.IsZero() {
		nextArg = &next
	}
	// LEAST skips a NULL $5 (no own time), keeping the wake.
	tag, err := db.pool.Exec(ctx, `UPDATE due_work SET last_run = $4,
		next_due = CASE WHEN $6 = 0 AND due_work.next_due < due_work.held_until
			THEN LEAST(due_work.next_due, $5::timestamptz) ELSE $5::timestamptz END,
		failures = $6, holder = '', held_until = NULL
		WHERE job = $1 AND repo = $2 AND holder = $3`,
		job, dueRepoKey(repo), holder, ran, nextArg, max(failures, 0))
	return tag.RowsAffected() > 0, err
}

// MaxDropStaleDueWork caps the rows one DropStaleDueWork call drops.
const MaxDropStaleDueWork = 200

// DropStaleDueWork drops due_work rows of per-copy jobs (a job named
// prefix + a copy's ID, for each of prefixes) that no copy has run, leased
// or had due since before idleBefore: their copy has stopped, and nothing
// else ever runs or drops them. Jobs named in keep (the caller's own) are
// never dropped. It drops at most n rows (capped at MaxDropStaleDueWork)
// and returns how many; it skips rows another copy's call is deleting, so
// copies running it at once never wait on or repeat each other.
func (db *DB) DropStaleDueWork(ctx context.Context, prefixes, keep []string, idleBefore time.Time, n int) (int64, error) {
	if len(prefixes) == 0 || n <= 0 {
		return 0, nil
	}
	n = min(n, MaxDropStaleDueWork)
	patterns := make([]string, 0, len(prefixes))
	for _, p := range prefixes {
		if p == "" {
			return 0, errors.New("due work: a per-copy job prefix can't be empty")
		}
		patterns = append(patterns, likeEscaper.Replace(p)+"%")
	}
	if keep == nil {
		keep = []string{}
	}
	tag, err := db.pool.Exec(ctx, `DELETE FROM due_work WHERE (repo, job) IN (
		SELECT repo, job FROM due_work
		WHERE job LIKE ANY($1) AND job <> ALL($2)
		AND COALESCE(last_run, '-infinity') < $3
		AND COALESCE(held_until, '-infinity') < $3
		AND COALESCE(next_due, '-infinity') < $3
		ORDER BY COALESCE(last_run, '-infinity'), job, repo LIMIT $4
		FOR UPDATE SKIP LOCKED)`, patterns, keep, idleBefore, n)
	return tag.RowsAffected(), err
}

// likeEscaper makes text match itself in a LIKE pattern.
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
