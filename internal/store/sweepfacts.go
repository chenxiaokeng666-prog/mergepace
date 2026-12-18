package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// SweepRepo is what the merge-check sweep saved of one repository's pace
// (#3697): its last event, agent call or page visit (Active), when the
// sweep last listed its pull requests (Listed; zero: never) and whether
// agent pull requests were open then (Busy). Found is false when nothing
// is saved.
type SweepRepo struct {
	Found  bool
	Active time.Time
	Listed time.Time
	Busy   bool
}

// SweepPull is what the merge-check sweep saved of one open pull request:
// the head its last check was decided on and when (CheckedAt; zero: no
// check saved), since when that check waited for CI (CISince; zero: it
// didn't), whether it failed, and its last event (EventAt; zero: none
// saved).
type SweepPull struct {
	Number    int
	Head      string
	CheckedAt time.Time
	CISince   time.Time
	Failed    bool
	EventAt   time.Time
}

// SweepSave is one repository's changed sweep facts: its pace (Active must
// be set; a zero Listed keeps the saved one) and its pull requests whose
// check or event changed. With OpenKnown, the rows of its pull requests
// not in Open (closed since) are deleted.
type SweepSave struct {
	Repo      string
	Active    time.Time
	Listed    time.Time
	Busy      bool
	Pulls     []SweepPull
	Open      []int
	OpenKnown bool
}

// SweepBatch is one save of the sweep's facts (SaveSweepFacts): Saves,
// each repository's changes; ForgetAllPulls deletes every pull request's
// row first (some changes couldn't be kept, so no copy may skip a check on
// rows that may be out of date); repositories quiet since before
// StopBefore are deleted, and past MostRepos the quietest; each keeps at
// most MostPulls pull requests' rows.
type SweepBatch struct {
	Saves          []SweepSave
	ForgetAllPulls bool
	StopBefore     time.Time
	MostRepos      int
	MostPulls      int
}

// SweepFacts returns repo's saved sweep pace and at most most of its pull
// requests' rows, the latest first.
func (db *DB) SweepFacts(ctx context.Context, repo string, most int) (SweepRepo, []SweepPull, error) {
	repo = strings.ToLower(repo)
	var r SweepRepo
	var listed *time.Time
	err := db.pool.QueryRow(ctx, `SELECT active, listed, busy FROM sweep_repos WHERE repo = $1`, repo).Scan(&r.Active, &listed, &r.Busy)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return SweepRepo{}, nil, nil
	case err != nil:
		return SweepRepo{}, nil, err
	}
	r.Found = true
	if listed != nil {
		r.Listed = *listed
	}
	rows, err := db.pool.Query(ctx, `SELECT number, head, checked_at, ci_since, failed, event_at FROM sweep_pulls
		WHERE repo = $1 ORDER BY GREATEST(checked_at, event_at) DESC NULLS LAST, number LIMIT $2`, repo, max(most, 0))
	if err != nil {
		return SweepRepo{}, nil, err
	}
	defer rows.Close()
	var out []SweepPull
	for rows.Next() {
		var p SweepPull
		var checked, since, event *time.Time
		if err := rows.Scan(&p.Number, &p.Head, &checked, &since, &p.Failed, &event); err != nil {
			return SweepRepo{}, nil, err
		}
		p.CheckedAt, p.CISince, p.EventAt = timeOrZero(checked), timeOrZero(since), timeOrZero(event)
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return SweepRepo{}, nil, err
	}
	return r, out, nil
}

// SaveSweepFacts writes b, one transaction per repository, merging with
// what another copy saved: the latest Active and Listed are kept, Busy
// goes with the latest listing, and a pull request's check (head, CISince,
// Failed) with its latest CheckedAt, its event with the latest EventAt.
// Then it deletes repositories quiet since before b.StopBefore, and past
// b.MostRepos the quietest, with their pull requests' rows.
func (db *DB) SaveSweepFacts(ctx context.Context, b SweepBatch) error {
	if b.MostRepos <= 0 || b.MostPulls <= 0 {
		return errors.New("store: saving sweep facts needs caps")
	}
	for _, s := range b.Saves {
		if s.Repo == "" || s.Active.IsZero() {
			return errors.New("store: sweep facts need a repository and its last activity")
		}
	}
	if b.ForgetAllPulls {
		if _, err := db.pool.Exec(ctx, `DELETE FROM sweep_pulls`); err != nil {
			return err
		}
	}
	// One order on every copy, so two copies' writes wait rather than
	// deadlock.
	saves := slices.Clone(b.Saves)
	slices.SortFunc(saves, func(a, b SweepSave) int { return strings.Compare(strings.ToLower(a.Repo), strings.ToLower(b.Repo)) })
	for _, s := range saves {
		if err := db.saveSweepRepo(ctx, s, b.MostPulls); err != nil {
			return err
		}
	}
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `WITH gone AS (DELETE FROM sweep_repos WHERE active < $1 RETURNING repo)
		DELETE FROM sweep_pulls WHERE repo IN (SELECT repo FROM gone)`, b.StopBefore.UTC()); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `WITH gone AS (DELETE FROM sweep_repos WHERE repo IN (
			SELECT repo FROM sweep_repos ORDER BY active DESC, repo OFFSET $1) RETURNING repo)
		DELETE FROM sweep_pulls WHERE repo IN (SELECT repo FROM gone)`, b.MostRepos); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (db *DB) saveSweepRepo(ctx context.Context, s SweepSave, mostPulls int) error {
	repo := strings.ToLower(s.Repo)
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `INSERT INTO sweep_repos (repo, active, listed, busy) VALUES ($1, $2, $3, $4)
		ON CONFLICT (repo) DO UPDATE SET
			active = GREATEST(sweep_repos.active, EXCLUDED.active),
			busy = CASE WHEN EXCLUDED.listed IS NOT NULL AND (sweep_repos.listed IS NULL OR EXCLUDED.listed >= sweep_repos.listed)
				THEN EXCLUDED.busy ELSE sweep_repos.busy END,
			listed = GREATEST(sweep_repos.listed, EXCLUDED.listed)`,
		repo, s.Active.UTC(), nullTime(s.Listed), s.Busy); err != nil {
		return err
	}
	for _, p := range s.Pulls {
		if p.Number <= 0 || p.CheckedAt.IsZero() && p.EventAt.IsZero() {
			continue
		}
		if _, err := tx.Exec(ctx, `INSERT INTO sweep_pulls (repo, number, head, checked_at, ci_since, failed, event_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (repo, number) DO UPDATE SET
				head = CASE WHEN EXCLUDED.checked_at IS NOT NULL AND (sweep_pulls.checked_at IS NULL OR EXCLUDED.checked_at >= sweep_pulls.checked_at)
					THEN EXCLUDED.head ELSE sweep_pulls.head END,
				ci_since = CASE WHEN EXCLUDED.checked_at IS NOT NULL AND (sweep_pulls.checked_at IS NULL OR EXCLUDED.checked_at >= sweep_pulls.checked_at)
					THEN EXCLUDED.ci_since ELSE sweep_pulls.ci_since END,
				failed = CASE WHEN EXCLUDED.checked_at IS NOT NULL AND (sweep_pulls.checked_at IS NULL OR EXCLUDED.checked_at >= sweep_pulls.checked_at)
					THEN EXCLUDED.failed ELSE sweep_pulls.failed END,
				checked_at = GREATEST(sweep_pulls.checked_at, EXCLUDED.checked_at),
				event_at = GREATEST(sweep_pulls.event_at, EXCLUDED.event_at)`,
			repo, p.Number, p.Head, nullTime(p.CheckedAt), nullTime(p.CISince), p.Failed, nullTime(p.EventAt)); err != nil {
			return err
		}
	}
	if s.OpenKnown {
		open := s.Open
		if open == nil {
			open = []int{}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM sweep_pulls WHERE repo = $1 AND NOT (number = ANY($2))`, repo, open); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM sweep_pulls WHERE (repo, number) IN (
			SELECT repo, number FROM sweep_pulls WHERE repo = $1
			ORDER BY GREATEST(checked_at, event_at) DESC NULLS LAST, number OFFSET $2)`, repo, mostPulls); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// timeOrZero is *t, or the zero time for NULL.
func timeOrZero(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}
