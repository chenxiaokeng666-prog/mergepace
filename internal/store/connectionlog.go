package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mergepace/mergepace/internal/wording"
)

// The read and write log of connections (#980; docs/design/access,
// "Data": "Reads and writes through connections go to a separate read
// log, kept 90 days, at most 100,000 rows per organization (oldest first
// out)"). Migration 0082_connection_use.sql says what each column holds.

// ConnectionLogKeep is how long a row of the read and write log is kept.
const ConnectionLogKeep = 90 * 24 * time.Hour

// MaxConnectionLog is the most rows of the read and write log one
// organization keeps.
const MaxConnectionLog = 100_000

// connectionLogPrune bounds the rows one add deletes, so an add stays
// quick; the next adds delete the rest.
const connectionLogPrune = 500

// ConnectionUse is one row of the read and write log: one call checked
// against a connection's scope. Never an address path or query, a header,
// a body or a secret.
type ConnectionUse struct {
	ID           int64
	Org          string // the connection's organization; kept in lower case
	ConnectionID string
	Repo         string // the connection's repository (repository level)
	Integration  string
	At           time.Time
	// Caller is what made the call ("page", "task source" …); By is the
	// person or agent key behind it when one is known.
	Caller string
	By     string
	Method string
	Write  bool
	// Target is the host and port called.
	Target string
	// ReachKey and ReachEntry are what the call reached in the scope.
	ReachKey   string
	ReachEntry string
	// For is the repository the call was made for ("" for a test).
	For     string
	Outcome string // refused, failed or ok
	Status  int
}

// AddConnectionUse adds u to the read and write log and prunes its
// organization's rows older than ConnectionLogKeep and beyond
// MaxConnectionLog, oldest first, in the same transaction.
func (db *DB) AddConnectionUse(ctx context.Context, u ConnectionUse) error {
	return db.addConnectionUse(ctx, u, MaxConnectionLog)
}

func (db *DB) addConnectionUse(ctx context.Context, u ConnectionUse, most int64) error {
	org := strings.ToLower(strings.TrimSpace(u.Org))
	if org == "" || u.ConnectionID == "" || u.Integration == "" || u.Method == "" || u.Outcome == "" {
		return errors.New("a connection's log row names its organization, connection, integration, method and outcome")
	}
	return pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		// The organization's count row is the per-organization lock: two
		// adds for it take turns, other organizations don't wait.
		var n int64
		if err := tx.QueryRow(ctx, `INSERT INTO connection_log_counts (org, n) VALUES ($1, 1)
			ON CONFLICT (org) DO UPDATE SET n = connection_log_counts.n + 1 RETURNING n`, org).Scan(&n); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO connection_log (org, connection_id, repo, integration, at, caller, by_login, method, write, target, reach_key, reach_entry, for_repo, outcome, status)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)`,
			org, wording.Clip(u.ConnectionID, 40), wording.Clip(u.Repo, 200), wording.Clip(u.Integration, 40), u.At.UTC(), wording.Clip(u.Caller, 60), wording.Clip(u.By, 100),
			wording.Clip(u.Method, 10), u.Write, wording.Clip(u.Target, 260), wording.Clip(u.ReachKey, 40), wording.Clip(u.ReachEntry, 200), wording.Clip(u.For, 200),
			wording.Clip(u.Outcome, 10), u.Status); err != nil {
			return err
		}
		gone := int64(0)
		tag, err := tx.Exec(ctx, `DELETE FROM connection_log WHERE id IN (
			SELECT id FROM connection_log WHERE org = $1 AND at < $2 ORDER BY at LIMIT $3)`,
			org, u.At.UTC().Add(-ConnectionLogKeep), connectionLogPrune)
		if err != nil {
			return err
		}
		gone += tag.RowsAffected()
		if over := n - gone - most; over > 0 {
			tag, err := tx.Exec(ctx, `DELETE FROM connection_log WHERE id IN (
				SELECT id FROM connection_log WHERE org = $1 ORDER BY id LIMIT $2)`, org, min(over, connectionLogPrune))
			if err != nil {
				return err
			}
			gone += tag.RowsAffected()
		}
		if gone > 0 {
			_, err = tx.Exec(ctx, `UPDATE connection_log_counts SET n = greatest(n - $2, 0) WHERE org = $1`, org, gone)
		}
		return err
	})
}

// DeleteOldConnectionLog deletes every organization's read and write log
// rows older than ConnectionLogKeep before now, also for organizations
// that add no rows any more (#2645), and lowers each organization's count
// by what it deleted. It works one organization at a time in batches of
// connectionLogPrune rows (each batch its own transaction, using the
// (org, at) index), and returns how many rows it deleted. After an error
// the rows deleted so far stay deleted; the next run goes on.
func (db *DB) DeleteOldConnectionLog(ctx context.Context, now time.Time) (int64, error) {
	rows, err := db.pool.Query(ctx, `SELECT org FROM connection_log_counts WHERE n > 0 ORDER BY org`)
	if err != nil {
		return 0, err
	}
	orgs, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return 0, err
	}
	cutoff := now.UTC().Add(-ConnectionLogKeep)
	var total int64
	for _, org := range orgs {
		for {
			if err := ctx.Err(); err != nil {
				return total, err
			}
			var gone int64
			err := pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
				// Take the organization's count row first: it is the
				// organization's lock, in the same order as adds, so a
				// prune and an add never wait on each other's rows.
				if _, err := tx.Exec(ctx, `UPDATE connection_log_counts SET n = n WHERE org = $1`, org); err != nil {
					return err
				}
				tag, err := tx.Exec(ctx, `DELETE FROM connection_log WHERE id IN (
					SELECT id FROM connection_log WHERE org = $1 AND at < $2 ORDER BY at LIMIT $3)`,
					org, cutoff, connectionLogPrune)
				if err != nil {
					return err
				}
				gone = tag.RowsAffected()
				if gone > 0 {
					_, err = tx.Exec(ctx, `UPDATE connection_log_counts SET n = greatest(n - $2, 0) WHERE org = $1`, org, gone)
				}
				return err
			})
			if err != nil {
				return total, err
			}
			total += gone
			if gone < connectionLogPrune {
				break
			}
		}
	}
	return total, nil
}

// ConnectionLog returns the latest rows of connection id's read and write
// log, newest first, at most limit (1 to 200).
func (db *DB) ConnectionLog(ctx context.Context, id string, limit int) ([]ConnectionUse, error) {
	limit = max(1, min(limit, 200))
	rows, err := db.pool.Query(ctx, `SELECT id, org, connection_id, repo, integration, at, caller, by_login, method, write, target, reach_key, reach_entry, for_repo, outcome, status
		FROM connection_log WHERE connection_id = $1 ORDER BY id DESC LIMIT $2`, id, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ConnectionUse
	for rows.Next() {
		var u ConnectionUse
		if err := rows.Scan(&u.ID, &u.Org, &u.ConnectionID, &u.Repo, &u.Integration, &u.At, &u.Caller, &u.By, &u.Method, &u.Write,
			&u.Target, &u.ReachKey, &u.ReachEntry, &u.For, &u.Outcome, &u.Status); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}
