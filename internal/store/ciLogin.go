package store

// CI sign-in with identity tokens (#564): finding the start a CI run
// belongs to, and the one-exchange rule. Design: docs/design/launch/README.md
// ("CI jobs sign in to Mergepace without a key").

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// CIStart is a start a CI run belongs to, with what its launcher says.
type CIStart struct {
	Repo, ID string // the start's repository and start ID
	Role     string // from the start record
	At       time.Time
	// Rule and PR are why it was made (the start record's rule and pull
	// request; PR 0 when none), so ci-login needs no second read of it.
	Rule string
	PR   int
	// LauncherID, Workflow and Tier are its launcher's: Workflow is the
	// workflow file the launcher starts (its URL field).
	LauncherID, Workflow, Tier string
	// Host and RepoID are the launcher's repository by its code host's
	// stable ID; empty when not filled in yet.
	Host, RepoID string
}

// maxCIStarts bounds the starts StartsByRun returns: one is expected.
const maxCIStarts = 2

// StartsByRun returns the starts of launchers of kind whose saved run ID is
// runID, newest first (at most 2: more than one means the run can't be
// told apart, and the caller refuses). Starts whose launcher was removed
// aren't returned.
func (db *DB) StartsByRun(ctx context.Context, kind, runID string) ([]CIStart, error) {
	if runID == "" || !validRunID(runID) {
		return nil, nil
	}
	return db.startsByRun(ctx, kind, runID)
}

// startsByRun is StartsByRun's query. It matches no start for an empty
// runID on its own too (it asks for a run ID that isn't empty): a start
// whose run ID wasn't saved must never be taken for a CI run's.
func (db *DB) startsByRun(ctx context.Context, kind, runID string) ([]CIStart, error) {
	rows, err := db.pool.Query(ctx, `SELECT s.repo, s.id, s.role, s.at, s.rule, s.pr, l.id, l.url, l.tier, l.host, l.repo_id FROM launcher_starts s
		JOIN launchers l ON l.id = s.launcher_id AND lower(l.repo) = lower(s.repo)
		WHERE s.run_id = $1 AND s.run_id <> '' AND l.kind = $2
		ORDER BY s.at DESC LIMIT $3`, runID, kind, maxCIStarts)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CIStart
	for rows.Next() {
		var s CIStart
		if err := rows.Scan(&s.Repo, &s.ID, &s.Role, &s.At, &s.Rule, &s.PR, &s.LauncherID, &s.Workflow, &s.Tier, &s.Host, &s.RepoID); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// maxCITokenID bounds a saved token ID, in bytes.
const maxCITokenID = 500

// ErrCITokenID is returned by UseCIToken for a token ID it can't keep.
var ErrCITokenID = errors.New("the identity token's ID is empty or too long")

// UseCIToken records that the identity token tokenID was exchanged for
// repo's start startID, keeping the record until keepUntil. It reports
// false, recording nothing, when the token or the start was used before
// (on any server copy). Records past their time are dropped first.
func (db *DB) UseCIToken(ctx context.Context, tokenID, repo, startID string, keepUntil, now time.Time) (bool, error) {
	if tokenID == "" || len(tokenID) > maxCITokenID {
		return false, ErrCITokenID
	}
	if _, err := db.pool.Exec(ctx, `DELETE FROM ci_logins WHERE expires < $1`, now); err != nil {
		return false, err
	}
	tag, err := db.pool.Exec(ctx, `INSERT INTO ci_logins (token_id, repo, start_id, at, expires) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT DO NOTHING`, tokenID, repo, startID, now, keepUntil)
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}
