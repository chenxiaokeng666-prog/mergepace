package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// PostedCheck is what a pull request's merge rules check last posted
// (#4008): saved so a restart or another server copy doesn't post the same
// result again.
type PostedCheck struct {
	Repo     string
	PR       int
	Head     string
	Sig      string // the posted result's signature
	Status   string // success, failure, in_progress …
	Settings string // the settings versions it was decided with
	Posted   time.Time
	CISince  time.Time // zero when it doesn't wait for CI
}

// postedChecksKeep is how long a row nobody posted again is kept: a pull
// request open longer is posted again once, as without a saved row.
const postedChecksKeep = 14 * 24 * time.Hour

// SavePostedCheck saves what was posted on c.Repo#c.PR, replacing the row
// before, and deletes rows not posted for postedChecksKeep.
func (db *DB) SavePostedCheck(ctx context.Context, c PostedCheck) error {
	var ci any
	if !c.CISince.IsZero() {
		ci = c.CISince
	}
	if _, err := db.pool.Exec(ctx, `INSERT INTO posted_checks (repo_key, pr, head, sig, status, settings, posted_at, ci_since)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (repo_key, pr) DO UPDATE SET head = EXCLUDED.head, sig = EXCLUDED.sig, status = EXCLUDED.status,
			settings = EXCLUDED.settings, posted_at = EXCLUDED.posted_at, ci_since = EXCLUDED.ci_since`,
		strings.ToLower(c.Repo), c.PR, c.Head, c.Sig, c.Status, c.Settings, c.Posted, ci); err != nil {
		return err
	}
	_, err := db.pool.Exec(ctx, `DELETE FROM posted_checks WHERE posted_at < $1`, c.Posted.Add(-postedChecksKeep))
	return err
}

// PostedCheckOf is what was last posted on repo#pr; ok is false when
// nothing is saved.
func (db *DB) PostedCheckOf(ctx context.Context, repo string, pr int) (PostedCheck, bool, error) {
	c := PostedCheck{Repo: repo, PR: pr}
	var ci *time.Time
	err := db.pool.QueryRow(ctx, `SELECT head, sig, status, settings, posted_at, ci_since FROM posted_checks WHERE repo_key = $1 AND pr = $2`,
		strings.ToLower(repo), pr).Scan(&c.Head, &c.Sig, &c.Status, &c.Settings, &c.Posted, &ci)
	if errors.Is(err, pgx.ErrNoRows) {
		return PostedCheck{}, false, nil
	}
	if err != nil {
		return PostedCheck{}, false, err
	}
	if ci != nil {
		c.CISince = *ci
	}
	return c, true, nil
}
