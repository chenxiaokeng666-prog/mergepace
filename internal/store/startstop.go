package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// StartStop is what StopStart saved for a start: the launcher that made
// it and the run ID its platform gave ("" when none), for the launcher
// adapter's own stop, and whether this call stopped it.
type StartStop struct {
	LauncherID string
	RunID      string
	// First is false when the start was stopped already: the first stop,
	// and who made it, stay.
	First bool
}

// StopStart records that a person (by, their login; byID, their account
// ID, 0 without sign-in) stopped the run of repo's start startID at at
// ("Stop this run", #1020): every later call of that run is refused
// (StartStopped). The run counts as ended too, at at unless it ended
// before, so it no longer counts as running on any server copy. The check
// and the change are one transaction on a locked row, so two copies can't
// both be first.
// ok is false when repo has no such start.
func (db *DB) StopStart(ctx context.Context, repo, startID string, at time.Time, by string, byID int64) (StartStop, bool, error) {
	var st StartStop
	err := pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		// The row is locked by its ID, not by where it sits (ctid): a
		// write to it that commits meanwhile moves it, and a join on its
		// old place would find no row and stop nothing.
		var first bool
		if err := tx.QueryRow(ctx, `SELECT launcher_id, run_id, stopped IS NULL FROM launcher_starts
			WHERE lower(repo) = lower($1) AND id = $2 FOR UPDATE`,
			repo, strings.ToLower(startID)).Scan(&st.LauncherID, &st.RunID, &first); err != nil {
			return err
		}
		st.First = first
		_, err := tx.Exec(ctx, `UPDATE launcher_starts SET
				stopped = COALESCE(stopped, $3),
				stopped_by = CASE WHEN stopped IS NULL THEN $4 ELSE stopped_by END,
				stopped_by_id = CASE WHEN stopped IS NULL THEN $5 ELSE stopped_by_id END,
				ended = COALESCE(ended, $3)
			WHERE lower(repo) = lower($1) AND id = $2`,
			repo, strings.ToLower(startID), at, by, byID)
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return StartStop{}, false, nil
	}
	if err != nil {
		return StartStop{}, false, err
	}
	return st, true, nil
}

// StartStopped reports whether a person stopped the run of repo's start
// startID (StopStart). A start that doesn't exist isn't stopped.
func (db *DB) StartStopped(ctx context.Context, repo, startID string) (bool, error) {
	var stopped bool
	err := db.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM launcher_starts
		WHERE lower(repo) = lower($1) AND id = $2 AND stopped IS NOT NULL)`,
		repo, strings.ToLower(startID)).Scan(&stopped)
	return stopped, err
}

// StartStoppedAnywhere reports whether a person stopped the run of a start
// with ID startID in any repository (StopStart). A call under an agent name
// that ends in a start ID is that run's in every repository its key or
// connector session reaches, so its stop counts in each of them (start IDs
// are random). A start that doesn't exist isn't stopped.
func (db *DB) StartStoppedAnywhere(ctx context.Context, startID string) (bool, error) {
	var stopped bool
	err := db.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM launcher_starts
		WHERE id = $1 AND stopped IS NOT NULL)`,
		strings.ToLower(startID)).Scan(&stopped)
	return stopped, err
}

// StartStoppedRepos lists the repositories in which a person stopped the
// run of a start with ID startID (StopStart), at most most of them, in name
// order, so a caller can tell a stop in a repository it reaches from one in
// a repository it doesn't (a connector session, #4282). Start IDs are
// random, so there is almost always one at most; most below 1 lists none.
func (db *DB) StartStoppedRepos(ctx context.Context, startID string, most int) ([]string, error) {
	if most < 1 {
		return nil, nil
	}
	rows, err := db.pool.Query(ctx, `SELECT repo FROM launcher_starts
		WHERE id = $1 AND stopped IS NOT NULL ORDER BY lower(repo) LIMIT $2`,
		strings.ToLower(startID), most)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
