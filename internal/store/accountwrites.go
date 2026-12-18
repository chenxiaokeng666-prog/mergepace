package store

import (
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// accountWritesLock is the advisory lock key every NoteAccountWrite
// takes first (#3403). Its deletes reach every account's rows (the hour
// and the account cap), so a lock per account wouldn't stop two server
// copies deadlocking on them or both going past the caps; the
// transaction is a few index lookups, so waiting on it is short.
const accountWritesLock int32 = 0x61637772 // "acwr"

// NoteAccountWrite saves one content-creating write by the code host
// account login at at (#3377), so every server copy counts it
// (github.AccountWrites). In the same transaction it deletes the writes
// not after at less an hour, keeps only login's newest maxWrites, and,
// when login is new, keeps the maxAccounts accounts whose newest write is
// newest. Each call holds accountWritesLock, so copies at once neither
// deadlock nor go past the caps. An empty login saves nothing.
func (db *DB) NoteAccountWrite(ctx context.Context, login string, at time.Time, maxAccounts, maxWrites int) error {
	login = strings.ToLower(strings.TrimSpace(login))
	if login == "" {
		return nil
	}
	at = at.UTC()
	return pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1, 0)`, accountWritesLock); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM account_writes WHERE at <= $1`, at.Add(-time.Hour)); err != nil {
			return err
		}
		var known bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM account_writes WHERE login = $1)`, login).Scan(&known); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO account_writes (login, at) VALUES ($1, $2)`, login, at); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM account_writes WHERE id IN (
				SELECT id FROM account_writes WHERE login = $1 ORDER BY at DESC, id DESC OFFSET $2)`, login, maxWrites); err != nil {
			return err
		}
		if known {
			return nil
		}
		// A new account: past maxAccounts, those whose newest write is
		// oldest go (more than one only when maxAccounts got smaller).
		// The accounts are walked on account_writes_login_at, one index
		// lookup per account for its login and one for its newest write,
		// rather than grouping every row.
		_, err := tx.Exec(ctx, `WITH RECURSIVE logins(login) AS (
				(SELECT login FROM account_writes ORDER BY login LIMIT 1)
				UNION ALL
				SELECT (SELECT w.login FROM account_writes w WHERE w.login > l.login ORDER BY w.login LIMIT 1)
				FROM logins l WHERE l.login IS NOT NULL)
			DELETE FROM account_writes WHERE login IN (
				SELECT l.login FROM logins l WHERE l.login IS NOT NULL
				ORDER BY (SELECT max(w.at) FROM account_writes w WHERE w.login = l.login) DESC, l.login
				OFFSET $1)`, maxAccounts)
		return err
	})
}

// AccountWritesSince reads the write times after since, oldest first, of
// the accounts in logins (any case; every account when logins is nil)
// that have at least least writes after since.
func (db *DB) AccountWritesSince(ctx context.Context, logins []string, since time.Time, least int) (map[string][]time.Time, error) {
	var lower []string
	if logins != nil {
		lower = make([]string, 0, len(logins))
		for _, l := range logins {
			if l = strings.ToLower(strings.TrimSpace(l)); l != "" {
				lower = append(lower, l)
			}
		}
		if len(lower) == 0 {
			return nil, nil
		}
	}
	rows, err := db.pool.Query(ctx, `SELECT w.login, w.at FROM account_writes w
		WHERE w.at > $1 AND ($2::text[] IS NULL OR w.login = ANY($2::text[]))
		AND w.login IN (SELECT login FROM account_writes
			WHERE at > $1 AND ($2::text[] IS NULL OR login = ANY($2::text[]))
			GROUP BY login HAVING count(*) >= $3)
		ORDER BY w.login, w.at, w.id`, since.UTC(), lower, least)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out map[string][]time.Time
	for rows.Next() {
		var login string
		var at time.Time
		if err := rows.Scan(&login, &at); err != nil {
			return nil, err
		}
		if out == nil {
			out = map[string][]time.Time{}
		}
		out[login] = append(out[login], at.UTC())
	}
	return out, rows.Err()
}
