package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mergepace/mergepace/internal/usage"
)

// EndClaimTx ends the reservations of an agent that polls (no start ID)
// with its claim (claim_end), in the transaction that ends the claim,
// under the locks of the levels of chain (its Budgets; Now is when the
// claim ended). A run's reservations (with a start ID) stay: they end with
// its final report or its assumed row.
func EndClaimTx(ctx context.Context, tx pgx.Tx, chain ReserveChain, claimID string) (int64, error) {
	repo := strings.TrimSpace(chain.Repo)
	if repo == "" || claimID == "" || chain.Now.IsZero() {
		return 0, errors.New("EndClaimTx needs the repository, the claim ID and when the claim ended")
	}
	levels := make([]BudgetLevel, len(chain.Budgets))
	for i, b := range chain.Budgets {
		levels[i] = b.Level
	}
	lv, err := lockBudgetLevels(ctx, tx, repo, levels)
	if err != nil {
		return 0, err
	}
	key := repoLevelKey(lv)
	if key == "" {
		if key, err = repoKeyOf(ctx, tx, repo); err != nil {
			return 0, err
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE usage_reservations SET released_at = $3, released_why = $4
		WHERE `+byRepo(5)+` AND claim_id = $2 AND start_id = '' AND released_at IS NULL`,
		repo, claimID, chain.Now.UTC(), usage.ReleasedClaimEnd, key)
	return tag.RowsAffected(), err
}

// ---- Ending reservations and rebuilding buckets (build step U12, part 4) --
//
// docs/design/usage/README.md, "When reservations end" (rules 1, 3 and 4)
// and "Data › Buckets only where a budget is".

// releaseRefusedTx releases start's open reservations: its launcher refused
// the fire (limited or failed), so the run never started and nothing is
// assumed for it. The run's lock is already taken. Only lowering what is
// reserved, it needs no level's lock: a check that read before it saw more
// reserved, the stricter.
func releaseRefusedTx(ctx context.Context, tx pgx.Tx, repo, start string) (int64, error) {
	if strings.TrimSpace(start) == "" {
		return 0, nil
	}
	run := usageRun{repo: repo, start: start}
	if err := run.resolve(ctx, tx, ""); err != nil {
		return 0, err
	}
	tag, err := tx.Exec(ctx, `UPDATE usage_reservations SET released_at = now(), released_why = $3
		WHERE lower(repo) = ANY($1) AND start_id = $2 AND start_id <> '' AND released_at IS NULL`,
		run.names, start, usage.ReleasedRefused)
	return tag.RowsAffected(), err
}

// RunEnd is a run with a start ID that ended without a final report, as
// the stats worker found it (usage.RunEnded).
type RunEnd struct {
	StartID string
	// NeverCalled: the start never called in, so the launch design marks
	// it not working; only its setup reservation is assumed (it can't have
	// taken a task).
	NeverCalled bool
}

// Limits on EndRuns.
const (
	// maxRunEnds is the most runs one EndRuns call ends, the backstop's
	// included; the rest wait for the next call.
	maxRunEnds = 200
	// StaleRun is the backstop's backstop: a run whose newest reservation
	// is this old, and that still holds one open, ended long ago (a run
	// lasts at most a few hours) even if no list of ends named it, so its
	// reservations are released through an assumed row.
	StaleRun = 48 * time.Hour
)

// EndRuns ends the runs of repo in ends at now (rules 3 and 4): for each
// that made a reservation and has no final report that counts, it writes
// one assumed row (ON CONFLICT DO NOTHING) and releases the run's open
// reservations, in one transaction per run under the locks of the levels
// of count (the repository's chain with a usage budget) and the run's. The
// assumed amount is the high ends of every reservation the run made
// (released takeover_moved ones at their shrunk high end, as stored; only
// setup ones for a run that never called in) less what the run reported,
// at least 0, added to the buckets the way a report is (usage.Added, so a
// late report takes out exactly what was put in). A run whose final report
// counts has its open reservations released as final instead. Runs of repo
// still holding a reservation StaleRun after their newest one are ended
// too, whether or not ends names them. It says how many runs it ended.
// count is required: without it, assumed usage would miss its levels'
// buckets.
func (db *DB) EndRuns(ctx context.Context, repo string, ends []RunEnd, count *BudgetCount, now time.Time) (int, error) {
	repo = strings.TrimSpace(repo)
	if repo == "" || count == nil || now.IsZero() {
		return 0, errors.New("EndRuns needs the repository, how its reports count in budgets and the time")
	}
	now = now.UTC()
	never := map[string]bool{}
	var ids []string
	for _, e := range ends {
		id := strings.TrimSpace(e.StartID)
		if id == "" || len(id) > maxReserveStart {
			continue
		}
		if _, seen := never[id]; !seen {
			ids = append(ids, id)
		}
		never[id] = never[id] || e.NeverCalled
	}
	// The repository's key: runs started before it was renamed or
	// transferred have their reservations under the old name.
	key := repoLevelKey(count.Levels)
	if key == "" {
		if err := db.pool.QueryRow(ctx, `SELECT `+repoKeyByName, repo).Scan(&key); err != nil {
			return 0, err
		}
	}
	// Only runs with something to do: an open reservation, or reservations
	// with neither an assumed row nor a final report that counts (a final
	// report ignored since). One read for the whole list.
	rows, err := db.pool.Query(ctx, `SELECT DISTINCT r.start_id FROM usage_reservations r
		WHERE (lower(r.repo) = lower($1) OR (r.repo_key <> '' AND r.repo_key = $5)) AND r.start_id <> '' AND (
			(r.start_id = ANY($2) AND (r.released_at IS NULL OR (
				NOT EXISTS (SELECT 1 FROM usage_assumed a WHERE lower(a.repo) = lower(r.repo) AND a.start_id = r.start_id)
				AND NOT EXISTS (SELECT 1 FROM usage_reports p WHERE lower(p.repo) = lower(r.repo) AND p.start_id = r.start_id
					AND p.kind = 'final' AND p.ignored_at IS NULL))))
			OR (r.released_at IS NULL AND NOT EXISTS (SELECT 1 FROM usage_reservations n WHERE (lower(n.repo) = lower(r.repo)
				OR (n.repo_key <> '' AND n.repo_key = $5)) AND n.start_id = r.start_id AND n.created > $3)))
		ORDER BY r.start_id LIMIT $4`, repo, ids, now.Add(-StaleRun), maxRunEnds, key)
	if err != nil {
		return 0, err
	}
	todo, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return 0, err
	}
	n := 0
	for _, id := range todo {
		var ended bool
		err := pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
			var err error
			ended, err = endRunTx(ctx, tx, usageRun{repo: repo, start: id, key: key}, count, never[id], now)
			return err
		})
		if err != nil {
			return n, fmt.Errorf("ending run %s: %w", id, err)
		}
		if ended {
			n++
		}
	}
	return n, nil
}

// endRunTx ends one run (EndRuns) in tx and says whether it changed
// anything.
func endRunTx(ctx context.Context, tx pgx.Tx, run usageRun, c *BudgetCount, neverCalled bool, now time.Time) (bool, error) {
	lv, err := lockBudgetLevels(ctx, tx, run.repo, c.Levels)
	if err != nil {
		return false, err
	}
	if err := run.lock(ctx, tx); err != nil {
		return false, err
	}
	key := run.key
	if key == "" {
		key = repoLevelKey(lv)
	}
	if err := run.resolve(ctx, tx, key); err != nil {
		return false, err
	}
	var final bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM usage_reports WHERE lower(repo) = ANY($1) AND start_id = $2
		AND kind = 'final' AND ignored_at IS NULL)`, run.names, run.start).Scan(&final); err != nil {
		return false, err
	}
	release := func(why string) (bool, error) {
		tag, err := tx.Exec(ctx, `UPDATE usage_reservations SET released_at = $3, released_why = $4
			WHERE lower(repo) = ANY($1) AND start_id = $2 AND start_id <> '' AND released_at IS NULL`, run.names, run.start, now, why)
		return tag.RowsAffected() > 0, err
	}
	if final {
		// Reserved after its final report: that report already counts.
		return release(usage.ReleasedFinal)
	}
	var made int64
	var high, setup float64
	if err := tx.QueryRow(ctx, `SELECT count(*), coalesce(sum(high_end), 0), coalesce(sum(high_end) FILTER (WHERE kind = $3), 0)
		FROM usage_reservations WHERE lower(repo) = ANY($1) AND start_id = $2 AND start_id <> ''`,
		run.names, run.start, usage.ReserveSetup).Scan(&made, &high, &setup); err != nil {
		return false, err
	}
	if made == 0 {
		return false, nil
	}
	if neverCalled {
		high = setup
	}
	list, err := run.reports(ctx, tx, c, 0, now)
	if err != nil {
		return false, err
	}
	totals := make([]float64, len(list))
	for i, rr := range list {
		totals[i] = rr.total
	}
	reported := usage.Counted(totals)
	amount := usage.Assumed(high, reported)
	// One assumed row per run, under whichever of its names it was written.
	tag, err := tx.Exec(ctx, `INSERT INTO usage_assumed (repo, start_id, amount, written_at)
		SELECT $1, $2, $3, $4 WHERE NOT EXISTS (SELECT 1 FROM usage_assumed WHERE lower(repo) = ANY($5) AND start_id = $2)
		ON CONFLICT (lower(repo), start_id) DO NOTHING`, run.repo, run.start, amount, now, run.names)
	if err != nil {
		return false, err
	}
	wrote := tag.RowsAffected() > 0
	if wrote && amount > 0 {
		if err := run.describe(ctx, tx); err != nil {
			return false, err
		}
		cap, err := run.cap(ctx, tx, c)
		if err != nil {
			return false, err
		}
		own, shared := usage.Added(reported, reported+amount, cap)
		if err := run.addBuckets(ctx, tx, lv, "assumed", now, now, own, shared); err != nil {
			return false, err
		}
	}
	// Released with the assumed row; one already written (a run that came
	// back after it) keeps its amount, and nothing stays reserved for ever.
	released, err := release(usage.ReleasedAssumed)
	return wrote || released, err
}
