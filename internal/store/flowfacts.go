package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mergepace/mergepace/internal/stats"
)

// KeepFlowDays is how long a repository's flow facts rows are kept: as
// long as the other stats rows (stats.KeepRows).
const KeepFlowDays = stats.KeepRows

// MaxFlowDayRows caps the rows one FlowFactDays call reads.
const MaxFlowDayRows = 20000

// SaveFlowDays saves repo's flow facts days (#6464), one row per UTC day,
// replacing what an earlier refresh saved for those days, and deletes the
// repository's rows older than KeepFlowDays before now, in one
// transaction.
func (db *DB) SaveFlowDays(ctx context.Context, repo string, days []stats.FlowDay, now time.Time) error {
	name := strings.TrimSpace(repo)
	if name == "" {
		return errors.New("store: flow facts need their repository")
	}
	key := strings.ToLower(name)
	return pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		for _, d := range days {
			folders, err := json.Marshal(nonNilCounts(d.Folders))
			if err != nil {
				return err
			}
			skipped, err := json.Marshal(nonNilCounts(d.TrainSkipped))
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO flow_facts_daily (repo, day, name, folder_waits, folder_wait_seconds,
					folder_wait_longest, folders, trains_formed, train_skipped, deploys, test_runs_queued, queued_seconds,
					queued_longest, updated_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
				ON CONFLICT (repo, day) DO UPDATE SET name = EXCLUDED.name, folder_waits = EXCLUDED.folder_waits,
					folder_wait_seconds = EXCLUDED.folder_wait_seconds, folder_wait_longest = EXCLUDED.folder_wait_longest,
					folders = EXCLUDED.folders, trains_formed = EXCLUDED.trains_formed, train_skipped = EXCLUDED.train_skipped,
					deploys = EXCLUDED.deploys, test_runs_queued = EXCLUDED.test_runs_queued,
					queued_seconds = EXCLUDED.queued_seconds, queued_longest = EXCLUDED.queued_longest,
					updated_at = EXCLUDED.updated_at`,
				key, d.Date.UTC().Format(time.DateOnly), name, d.FolderWaits, d.FolderWaitSeconds, d.FolderWaitLongest, folders,
				d.TrainsFormed, skipped, d.Deploys, d.TestRunsQueued, d.QueuedSeconds, d.QueuedLongest, now.UTC()); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `DELETE FROM flow_facts_daily WHERE repo = $1 AND day < $2`,
			key, now.UTC().Add(-KeepFlowDays).Format(time.DateOnly))
		return err
	})
}

// FlowFactDays reads the saved flow facts days of repos (any case) from
// from up to, not including, to (UTC days), oldest first, at most
// MaxFlowDayRows rows.
func (db *DB) FlowFactDays(ctx context.Context, repos []string, from, to time.Time) ([]stats.FlowDay, error) {
	keys := make([]string, 0, len(repos))
	for _, r := range repos {
		if r = strings.ToLower(strings.TrimSpace(r)); r != "" {
			keys = append(keys, r)
		}
	}
	if len(keys) == 0 {
		return nil, nil
	}
	rows, err := db.pool.Query(ctx, `SELECT name, day, folder_waits, folder_wait_seconds, folder_wait_longest, folders,
			trains_formed, train_skipped, deploys, test_runs_queued, queued_seconds, queued_longest
		FROM flow_facts_daily WHERE repo = ANY($1) AND day >= $2 AND day < $3
		ORDER BY day, repo LIMIT $4`,
		keys, from.UTC().Format(time.DateOnly), to.UTC().Format(time.DateOnly), MaxFlowDayRows)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (stats.FlowDay, error) {
		var d stats.FlowDay
		var day time.Time
		var folders, skipped []byte
		if err := row.Scan(&d.Repo, &day, &d.FolderWaits, &d.FolderWaitSeconds, &d.FolderWaitLongest, &folders,
			&d.TrainsFormed, &skipped, &d.Deploys, &d.TestRunsQueued, &d.QueuedSeconds, &d.QueuedLongest); err != nil {
			return d, err
		}
		d.Date = time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC)
		d.Folders, d.TrainSkipped = map[string]int{}, map[string]int{}
		if err := json.Unmarshal(folders, &d.Folders); err != nil {
			return d, err
		}
		if err := json.Unmarshal(skipped, &d.TrainSkipped); err != nil {
			return d, err
		}
		return d, nil
	})
}

// nonNilCounts is m, or an empty map for nil, so the column holds {}.
func nonNilCounts(m map[string]int) map[string]int {
	if m == nil {
		return map[string]int{}
	}
	return m
}
