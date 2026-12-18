package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mergepace/mergepace/internal/codehost"
)

// Found entries per repository (codehost.FoundStore): what Mergepace found
// in each repository's default branch, saved with the head it came from.
// Unlike most of the store, they are read and written straight away, so
// every server copy uses the same ones (ui design, "Lists found in each
// repository").

var _ codehost.FoundStore = (*DB)(nil)

// foundLock is the first key of the found entries' advisory locks (the
// second is the repository's).
const foundLock int32 = 0x666e6465 // "fnde"

// LoadFound reads repo's saved found entries; ok is false when none are
// saved.
func (db *DB) LoadFound(ctx context.Context, repo string) (codehost.Found, bool, error) {
	return loadFound(ctx, db.pool, strings.ToLower(repo))
}

type queryRower interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func loadFound(ctx context.Context, q queryRower, repo string) (codehost.Found, bool, error) {
	var f codehost.Found
	var lists []byte
	err := q.QueryRow(ctx, `SELECT head, complete, cut_short, read_at, lists FROM found_entries WHERE repo = $1`, repo).
		Scan(&f.Head, &f.Complete, &f.CutShort, &f.ReadAt, &lists)
	if errors.Is(err, pgx.ErrNoRows) {
		return codehost.Found{}, false, nil
	}
	if err != nil {
		return codehost.Found{}, false, err
	}
	if err := json.Unmarshal(lists, &f.Lists); err != nil {
		return codehost.Found{}, false, err
	}
	f.ReadAt = f.ReadAt.UTC()
	return f, true, nil
}

// UpdateFound reads repo's saved entries (ok false: none), saves what fn
// returns when fn says it changed, and answers what is saved then. It holds
// the repository's advisory lock, so two server copies saving at once
// merge, one after the other.
func (db *DB) UpdateFound(ctx context.Context, repo string, fn func(saved codehost.Found, ok bool) (codehost.Found, bool)) (codehost.Found, error) {
	repo = strings.ToLower(repo)
	var out codehost.Found
	err := pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1, $2)`, foundLock, repoLockKey(repo)); err != nil {
			return err
		}
		saved, ok, err := loadFound(ctx, tx, repo)
		if err != nil {
			return err
		}
		next, changed := fn(saved, ok)
		if !changed {
			out = saved
			return nil
		}
		lists, err := json.Marshal(next.Lists)
		if err != nil {
			return err
		}
		// Microseconds, as PostgreSQL keeps them, so a later merge
		// compares like with like.
		next.ReadAt = next.ReadAt.UTC().Truncate(time.Microsecond)
		_, err = tx.Exec(ctx, `INSERT INTO found_entries (repo, head, complete, cut_short, read_at, lists, saved_at)
			VALUES ($1, $2, $3, $4, $5, $6, now())
			ON CONFLICT (repo) DO UPDATE SET head = $2, complete = $3, cut_short = $4, read_at = $5, lists = $6, saved_at = now()`,
			repo, next.Head, next.Complete, next.CutShort, next.ReadAt, lists)
		out = next
		return err
	})
	if err != nil {
		return codehost.Found{}, err
	}
	return out, nil
}
