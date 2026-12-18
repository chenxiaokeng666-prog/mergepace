package store

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"
)

// Review rounds per task (#316; docs/design/usage/README.md, "Per task"):
// each "changes asked" on a task's pull requests is saved once
// (task_rounds), so a restart or another server copy counts the same
// rounds without reading the reviews again; a person's "Hand it out
// again" saves when the count starts over (task_round_marks). Rounds
// count once per pull request head (#4701): more reviews asking for
// changes on one unchanged head are the same round.

// maxTaskRounds bounds the rounds kept per repository: past it the oldest
// go first.
const maxTaskRounds = 5000

// maxTaskRoundMarks bounds the resets and label marks kept per repository:
// past it the oldest go first. A task reset long ago and still not done
// may then count its rounds from before the reset, which only asks a
// person once more.
const maxTaskRoundMarks = 1000

// maxRoundsRead bounds the tasks one TaskRounds call asks about.
const maxRoundsRead = 1000

// TaskRound is one "changes asked" on a task's pull request.
type TaskRound struct {
	// Task is the task's ref ("#12", or its branch); ReviewID the review
	// or verdict comment that asked (one round each).
	Task, ReviewID string
	PR             int
	// Head is the pull request's head commit the changes were asked on:
	// rounds with one head count as one. Empty (rounds saved before heads
	// were, #4701): the round counts on its own.
	Head string
	// At is when the changes were asked.
	At time.Time
}

// TaskRoundState is one task's review rounds since a person last handed it
// out again.
type TaskRoundState struct {
	Task string
	// Rounds is how many were asked since the reset (all, with none):
	// one per head, and one per round saved without a head.
	Rounds int
	// Last is when the newest counted round was asked.
	Last time.Time
	// Labelled: the agent-needs-person label was added since the reset.
	Labelled bool
	// PR is the pull request of the newest counted round (0 when none was
	// saved with one); ReviewIDs are the reviews that asked in the counted
	// rounds (each review, also several on one head), newest first, at
	// most MaxRoundReviews.
	PR        int
	ReviewIDs []string
}

// MaxRoundReviews is the most reviews one TaskRoundState lists.
const MaxRoundReviews = 10

// RecordTaskRounds saves rounds of repo. A round already saved (same task
// and review) keeps when it was first asked, and its head. Every server copy, and the same
// one after a restart, reads them (TaskRounds).
func (db *DB) RecordTaskRounds(ctx context.Context, repo string, rounds []TaskRound) error {
	if len(rounds) == 0 {
		return nil
	}
	repo = strings.ToLower(repo)
	tasks, reviews, heads := make([]string, 0, len(rounds)), make([]string, 0, len(rounds)), make([]string, 0, len(rounds))
	prs, ats := make([]int32, 0, len(rounds)), make([]time.Time, 0, len(rounds))
	for _, r := range rounds {
		if r.Task == "" || r.ReviewID == "" || r.At.IsZero() {
			return errors.New("store: a review round needs a task, a review and when it was asked")
		}
		tasks, reviews, heads = append(tasks, r.Task), append(reviews, r.ReviewID), append(heads, r.Head)
		prs, ats = append(prs, int32(r.PR)), append(ats, r.At.UTC())
	}
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `INSERT INTO task_rounds (repo, task, review_id, pr, asked_at, head)
		SELECT $1, t, r, p, a, h FROM unnest($2::text[], $3::text[], $4::int[], $5::timestamptz[], $6::text[]) AS x(t, r, p, a, h)
		ON CONFLICT (repo, task, review_id) DO NOTHING`, repo, tasks, reviews, prs, ats, heads)
	if err != nil {
		return err
	}
	if tag.RowsAffected() > 0 {
		if _, err := tx.Exec(ctx, `DELETE FROM task_rounds WHERE repo = $1 AND (task, review_id) IN (
				SELECT task, review_id FROM task_rounds WHERE repo = $1 ORDER BY asked_at DESC, task, review_id OFFSET $2)`,
			repo, maxTaskRounds); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// TaskRounds reads, for those of tasks (refs) with review rounds in repo,
// how many were asked after a person last handed the task out again
// (ResetTaskRounds). At most maxRoundsRead tasks are asked about; the rest
// count as none.
func (db *DB) TaskRounds(ctx context.Context, repo string, tasks []string) (map[string]TaskRoundState, error) {
	if len(tasks) > maxRoundsRead {
		tasks = tasks[:maxRoundsRead]
	}
	out := map[string]TaskRoundState{}
	if len(tasks) == 0 {
		return out, nil
	}
	return db.taskRounds(ctx, repo, tasks, 1)
}

// TasksSetAside lists repo's tasks with at least most review rounds since
// their last reset, the newest first, at most limit of them (the caller
// keeps those still open).
func (db *DB) TasksSetAside(ctx context.Context, repo string, most, limit int) ([]TaskRoundState, error) {
	got, err := db.taskRounds(ctx, repo, nil, max(most, 1))
	if err != nil {
		return nil, err
	}
	out := make([]TaskRoundState, 0, len(got))
	for _, s := range got {
		out = append(out, s)
	}
	slices.SortFunc(out, func(a, b TaskRoundState) int {
		return cmp.Or(b.Last.Compare(a.Last), cmp.Compare(a.Task, b.Task))
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// roundKey is what one round is, in SQL over task_rounds r: its pull
// request and head, or, for a round saved without a head, its own review
// (it starts with a word, a pull request number never does).
const roundKey = `CASE WHEN r.head = '' THEN 'review ' || r.review_id ELSE r.pr || ' ' || r.head END`

// taskRounds counts repo's rounds asked after each task's reset, for
// tasks (nil: every task) with at least least of them.
func (db *DB) taskRounds(ctx context.Context, repo string, tasks []string, least int) (map[string]TaskRoundState, error) {
	rows, err := db.pool.Query(ctx, `SELECT r.task, count(DISTINCT `+roundKey+`), max(r.asked_at),
			coalesce(bool_or(m.labelled_at IS NOT NULL AND (m.reset_at IS NULL OR m.labelled_at > m.reset_at)), false),
			(array_agg(r.pr ORDER BY r.asked_at DESC, r.review_id))[1],
			array_agg(r.review_id ORDER BY r.asked_at DESC, r.review_id)
		FROM task_rounds r LEFT JOIN task_round_marks m ON m.repo = r.repo AND m.task = r.task
		WHERE r.repo = $1 AND ($2::text[] IS NULL OR r.task = ANY($2::text[]))
			AND (m.reset_at IS NULL OR r.asked_at > m.reset_at)
		GROUP BY r.task HAVING count(DISTINCT `+roundKey+`) >= $3`, strings.ToLower(repo), tasks, least)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]TaskRoundState{}
	for rows.Next() {
		var s TaskRoundState
		if err := rows.Scan(&s.Task, &s.Rounds, &s.Last, &s.Labelled, &s.PR, &s.ReviewIDs); err != nil {
			return nil, err
		}
		s.Last = s.Last.UTC()
		if len(s.ReviewIDs) > MaxRoundReviews {
			s.ReviewIDs = s.ReviewIDs[:MaxRoundReviews]
		}
		out[s.Task] = s
	}
	return out, rows.Err()
}

// ResetTaskRounds saves that by, a person signed in on the web with write
// access, handed task out again in repo at at: only rounds asked after it
// count, and the label is added again if the task is set aside again. The
// caller checks the person's access; this only stores.
func (db *DB) ResetTaskRounds(ctx context.Context, repo, task, by string, at time.Time) error {
	if repo == "" || task == "" || by == "" {
		return errors.New("store: handing a task out again needs a repository, a task and who did it")
	}
	return db.markTaskRounds(ctx, repo, task, `INSERT INTO task_round_marks (repo, task, reset_at, reset_by, at)
		VALUES ($1, $2, $3, $4, $3)
		ON CONFLICT (repo, task) DO UPDATE SET reset_at = EXCLUDED.reset_at, reset_by = EXCLUDED.reset_by,
			labelled_at = NULL, at = EXCLUDED.at`, at.UTC(), by)
}

// MarkTaskRoundsLabelled saves that the agent-needs-person label was added
// to task's issue at at, so it isn't added again until the next reset.
func (db *DB) MarkTaskRoundsLabelled(ctx context.Context, repo, task string, at time.Time) error {
	if repo == "" || task == "" {
		return errors.New("store: a label mark needs a repository and a task")
	}
	return db.markTaskRounds(ctx, repo, task, `INSERT INTO task_round_marks (repo, task, labelled_at, at)
		VALUES ($1, $2, $3, $3)
		ON CONFLICT (repo, task) DO UPDATE SET labelled_at = EXCLUDED.labelled_at, at = EXCLUDED.at`, at.UTC())
}

// markTaskRounds runs upsert for repo's task, then keeps the newest
// maxTaskRoundMarks marks of repo.
func (db *DB) markTaskRounds(ctx context.Context, repo, task, upsert string, args ...any) error {
	repo = strings.ToLower(repo)
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, upsert, append([]any{repo, task}, args...)...); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM task_round_marks WHERE repo = $1 AND task IN (
			SELECT task FROM task_round_marks WHERE repo = $1 ORDER BY at DESC, task OFFSET $2)`,
		repo, maxTaskRoundMarks); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Claims given back per task (#5114): each one is saved (task_givebacks),
// so a restart or another server copy counts the same ones. Two in a row
// with no pull request for the task set it aside (route's GiveBackStore);
// a pull request for it, a change to its issue or a person's "Hand it out
// again" ends them (EndTaskGiveBacks), so the count starts over.

// maxTaskGiveBacks bounds the give-backs kept per repository: past it the
// oldest go first.
const maxTaskGiveBacks = 5000

// MaxGiveBacksRead is the most give-backs TaskGiveBacks lists per task,
// the newest first.
const MaxGiveBacksRead = 10

// TaskGiveBack is one claim on a task given back.
type TaskGiveBack struct {
	// At is when it was given back.
	At time.Time
	// Mark is the task's text and Paths line when it was given back (a
	// hash), "" when it wasn't known: a give-back with another mark was on
	// a task that has changed since.
	Mark string
	// Why is the one line the agent sent with release_claim, "" when it
	// sent none (#6491): its own words, outside text, shown and never
	// acted on.
	Why string
}

// SaveTaskGiveBack saves that a claim on task in repo was given back. The
// same moment saved again is kept once.
func (db *DB) SaveTaskGiveBack(ctx context.Context, repo, task string, g TaskGiveBack) error {
	if repo == "" || task == "" || g.At.IsZero() {
		return errors.New("store: a give-back needs a repository, a task and when it was given back")
	}
	repo = strings.ToLower(repo)
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `INSERT INTO task_givebacks (repo, task, given_at, mark, why) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (repo, task, given_at) DO NOTHING`, repo, task, g.At.UTC(), g.Mark, g.Why)
	if err != nil {
		return err
	}
	if tag.RowsAffected() > 0 {
		if _, err := tx.Exec(ctx, `DELETE FROM task_givebacks WHERE repo = $1 AND (task, given_at) IN (
				SELECT task, given_at FROM task_givebacks WHERE repo = $1 ORDER BY given_at DESC, task OFFSET $2)`,
			repo, maxTaskGiveBacks); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// TaskGiveBacks reads, for those of tasks (refs) with claims given back in
// repo, the newest MaxGiveBacksRead of them, newest first. At most
// maxRoundsRead tasks are asked about; the rest count as none, so they are
// never set aside for their give-backs. That is fine while a repository's
// open task list stays under 1,000 tasks.
func (db *DB) TaskGiveBacks(ctx context.Context, repo string, tasks []string) (map[string][]TaskGiveBack, error) {
	if len(tasks) > maxRoundsRead {
		tasks = tasks[:maxRoundsRead]
	}
	out := map[string][]TaskGiveBack{}
	if len(tasks) == 0 {
		return out, nil
	}
	rows, err := db.pool.Query(ctx, `SELECT task, given_at, mark, why FROM (
			SELECT task, given_at, mark, why, row_number() OVER (PARTITION BY task ORDER BY given_at DESC) AS n
			FROM task_givebacks WHERE repo = $1 AND task = ANY($2::text[])) g
		WHERE n <= $3 ORDER BY task, given_at DESC`, strings.ToLower(repo), tasks, MaxGiveBacksRead)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var task string
		var g TaskGiveBack
		if err := rows.Scan(&task, &g.At, &g.Mark, &g.Why); err != nil {
			return nil, err
		}
		g.At = g.At.UTC()
		out[task] = append(out[task], g)
	}
	return out, rows.Err()
}

// EndTaskGiveBacks forgets the claims on task in repo given back at or
// before upTo: a pull request for it opened, its issue changed, or a
// person handed it out again, so the count starts over.
func (db *DB) EndTaskGiveBacks(ctx context.Context, repo, task string, upTo time.Time) error {
	if repo == "" || task == "" {
		return errors.New("store: ending give-backs needs a repository and a task")
	}
	_, err := db.pool.Exec(ctx, `DELETE FROM task_givebacks WHERE repo = $1 AND task = $2 AND given_at <= $3`,
		strings.ToLower(repo), task, upTo.UTC())
	return err
}
