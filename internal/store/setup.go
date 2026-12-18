package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mergepace/mergepace/internal/setupcheck"
)

// The Setup page's latest rows per repository (#1200): the database's
// setupcheck.Saved, so every server copy shows the same rows. Repository
// names compare in any case, as elsewhere.

var _ setupcheck.Saved = (*DB)(nil)

// setupRowsMax bounds the rows one saved result holds, so odd input can't
// grow a row of the table.
const setupRowsMax = 100

// SaveSetup keeps res as its repository's latest result, unless a newer one
// is saved already (another copy checked it since). Each fact of res.Noted
// is kept when it is newer than the saved one, whichever result is newer
// (FirstRunDone keeps the earlier time); a zero Checked saves only those
// facts and leaves the rows.
func (db *DB) SaveSetup(ctx context.Context, res setupcheck.Result) error {
	rows := res.Rows
	if len(rows) > setupRowsMax {
		rows = rows[:setupRowsMax]
	}
	b, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	n := res.Noted
	var posted, rerunRefused *bool
	var postedAt, issueAt, rerunAt, firstDone *time.Time
	var refused *string
	if !n.CheckPostedAt.IsZero() {
		at := n.CheckPostedAt.UTC()
		postedAt = &at
		if n.CheckPosted == setupcheck.Yes || n.CheckPosted == setupcheck.No {
			p := n.CheckPosted == setupcheck.Yes
			posted = &p
		} // else NULL with its time: not read (nothing notes NotRead today)
	}
	if !n.IssueAt.IsZero() {
		r, at := n.IssueRefused, n.IssueAt.UTC()
		refused, issueAt = &r, &at
	}
	if !n.RerunAt.IsZero() {
		r, at := n.RerunRefused, n.RerunAt.UTC()
		rerunRefused, rerunAt = &r, &at
	}
	if !n.FirstRunDone.IsZero() {
		at := n.FirstRunDone.UTC()
		firstDone = &at
	}
	_, err = db.pool.Exec(ctx, `INSERT INTO setup_results (repo, rows, checked, posted, posted_at, issue_refused, issue_at, first_run_done, rerun_refused, rerun_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (lower(repo)) DO UPDATE SET
			repo = CASE WHEN setup_results.checked <= EXCLUDED.checked THEN EXCLUDED.repo ELSE setup_results.repo END,
			rows = CASE WHEN setup_results.checked <= EXCLUDED.checked THEN EXCLUDED.rows ELSE setup_results.rows END,
			checked = GREATEST(setup_results.checked, EXCLUDED.checked),
			posted = CASE WHEN EXCLUDED.posted_at > setup_results.posted_at OR (setup_results.posted_at IS NULL AND EXCLUDED.posted_at IS NOT NULL)
				THEN EXCLUDED.posted ELSE setup_results.posted END,
			posted_at = GREATEST(setup_results.posted_at, EXCLUDED.posted_at),
			issue_refused = CASE WHEN EXCLUDED.issue_at > setup_results.issue_at OR (setup_results.issue_at IS NULL AND EXCLUDED.issue_at IS NOT NULL)
				THEN EXCLUDED.issue_refused ELSE setup_results.issue_refused END,
			issue_at = GREATEST(setup_results.issue_at, EXCLUDED.issue_at),
			rerun_refused = CASE WHEN EXCLUDED.rerun_at > setup_results.rerun_at OR (setup_results.rerun_at IS NULL AND EXCLUDED.rerun_at IS NOT NULL)
				THEN EXCLUDED.rerun_refused ELSE setup_results.rerun_refused END,
			rerun_at = GREATEST(setup_results.rerun_at, EXCLUDED.rerun_at),
			first_run_done = LEAST(setup_results.first_run_done, EXCLUDED.first_run_done)`,
		res.Repo, b, res.Checked.UTC(), posted, postedAt, refused, issueAt, firstDone, rerunRefused, rerunAt)
	return err
}

// setupCols are the columns LoadSetup and LoadSetups read, in scanSetup's
// order.
const setupCols = `repo, rows, checked, posted, posted_at, issue_refused, issue_at, first_run_done, rerun_refused, rerun_at`

// scanSetup reads one row of setupCols. A fact never noted (NULL) stays
// zero: not read. A posted_at with a NULL posted (nothing writes one
// today) reads as NotRead too.
func scanSetup(row pgx.Row) (setupcheck.Result, error) {
	var res setupcheck.Result
	var b []byte
	var posted, rerunRefused *bool
	var postedAt, issueAt, rerunAt, firstDone *time.Time
	var refused *string
	if err := row.Scan(&res.Repo, &b, &res.Checked, &posted, &postedAt, &refused, &issueAt, &firstDone, &rerunRefused, &rerunAt); err != nil {
		return setupcheck.Result{}, err
	}
	if err := json.Unmarshal(b, &res.Rows); err != nil {
		return setupcheck.Result{}, err
	}
	if res.Checked.Equal(time.Time{}) {
		res.Checked = time.Time{} // only notes saved: not checked yet
	}
	if postedAt != nil {
		res.Noted.CheckPosted, res.Noted.CheckPostedAt = setupcheck.NotRead, *postedAt
		if posted != nil {
			res.Noted.CheckPosted = setupcheck.No
			if *posted {
				res.Noted.CheckPosted = setupcheck.Yes
			}
		}
	}
	if refused != nil && issueAt != nil {
		res.Noted.IssueRefused, res.Noted.IssueAt = *refused, *issueAt
	}
	if rerunRefused != nil && rerunAt != nil {
		res.Noted.RerunRefused, res.Noted.RerunAt = *rerunRefused, *rerunAt
	}
	if firstDone != nil {
		res.Noted.FirstRunDone = *firstDone
	}
	return res, nil
}

// LoadSetup is repo's latest saved result; false when none is saved.
func (db *DB) LoadSetup(ctx context.Context, repo string) (setupcheck.Result, bool, error) {
	res, err := scanSetup(db.pool.QueryRow(ctx, `SELECT `+setupCols+` FROM setup_results WHERE lower(repo) = lower($1)`, repo))
	if errors.Is(err, pgx.ErrNoRows) {
		return setupcheck.Result{}, false, nil
	}
	if err != nil {
		return setupcheck.Result{}, false, err
	}
	return res, true, nil
}

// LoadSetups is the latest saved result of each of repos that has one, by
// lower-case name, in one read.
func (db *DB) LoadSetups(ctx context.Context, repos []string) (map[string]setupcheck.Result, error) {
	names := make([]string, 0, len(repos))
	for _, r := range repos {
		names = append(names, strings.ToLower(r))
	}
	out := map[string]setupcheck.Result{}
	if len(names) == 0 {
		return out, nil
	}
	rows, err := db.pool.Query(ctx, `SELECT `+setupCols+` FROM setup_results WHERE lower(repo) = ANY($1)`, names)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		res, err := scanSetup(rows)
		if err != nil {
			return nil, err
		}
		out[strings.ToLower(res.Repo)] = res
	}
	return out, rows.Err()
}

// KeepSetup drops the saved results of every repository not in repos (the
// ones Mergepace is installed on).
func (db *DB) KeepSetup(ctx context.Context, repos []string) error {
	keep := make([]string, 0, len(repos))
	for _, r := range repos {
		keep = append(keep, strings.ToLower(r))
	}
	_, err := db.pool.Exec(ctx, `DELETE FROM setup_results WHERE NOT (lower(repo) = ANY($1))`, keep)
	return err
}
