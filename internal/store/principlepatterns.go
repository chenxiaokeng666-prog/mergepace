package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/mergepace/mergepace/internal/principles"
)

// The code and test patterns in force per repository for
// code_without_tests (#3677; docs/design/projects, "Rule checks (no
// AI)"). Like the found entries (found.go), they are read and written
// straight away, so every server copy uses the same ones.

// patternsLock is the first key of the patterns' advisory locks (the
// second is the repository's).
const patternsLock int32 = 0x70617474 // "patt"

// PrinciplePatterns reads repo's saved patterns; ok is false when none are
// saved.
func (db *DB) PrinciplePatterns(ctx context.Context, repo string) (principles.Patterns, bool, error) {
	return loadPatterns(ctx, db.pool, strings.ToLower(repo))
}

func loadPatterns(ctx context.Context, q queryRower, repo string) (principles.Patterns, bool, error) {
	var raw []byte
	err := q.QueryRow(ctx, `SELECT patterns FROM principle_patterns WHERE repo = $1`, repo).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return principles.Patterns{}, false, nil
	}
	if err != nil {
		return principles.Patterns{}, false, err
	}
	var p principles.Patterns
	if err := json.Unmarshal(raw, &p); err != nil {
		return principles.Patterns{}, false, err
	}
	return p, true, nil
}

// UpdatePrinciplePatterns reads repo's saved patterns (ok false: none),
// saves what fn returns when fn says it changed, and answers what is saved
// then. It holds the repository's advisory lock, so two server copies (a
// check finding a new pattern and an admin accepting one) go one after
// the other, each from what the other saved.
func (db *DB) UpdatePrinciplePatterns(ctx context.Context, repo string, fn func(saved principles.Patterns, ok bool) (principles.Patterns, bool)) (principles.Patterns, error) {
	if repo == "" {
		return principles.Patterns{}, errors.New("store: patterns need a repository")
	}
	repo = strings.ToLower(repo)
	var out principles.Patterns
	err := pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1, $2)`, patternsLock, repoLockKey(repo)); err != nil {
			return err
		}
		saved, ok, err := loadPatterns(ctx, tx, repo)
		if err != nil {
			return err
		}
		next, changed := fn(saved, ok)
		if !changed {
			out = saved
			return nil
		}
		raw, err := json.Marshal(next)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO principle_patterns (repo, patterns, saved_at) VALUES ($1, $2, now())
			ON CONFLICT (repo) DO UPDATE SET patterns = $2, saved_at = now()`, repo, raw)
		out = next
		return err
	})
	if err != nil {
		return principles.Patterns{}, err
	}
	return out, nil
}
