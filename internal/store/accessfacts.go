package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// AccessFact is one saved answer about access (access_facts, #4009): what
// the code host answered and when it was read.
type AccessFact struct {
	Value string
	At    time.Time
}

// AccessFact is the saved answer of kind for repo (any case) and key, with
// found false when none is saved. The caller decides whether it is still
// young enough to use.
func (db *DB) AccessFact(ctx context.Context, kind, repo, key string) (AccessFact, bool, error) {
	var f AccessFact
	err := db.pool.QueryRow(ctx, `SELECT value, read_at FROM access_facts
		WHERE kind = $1 AND repo_key = $2 AND key = $3`, kind, strings.ToLower(repo), key).Scan(&f.Value, &f.At)
	if errors.Is(err, pgx.ErrNoRows) {
		return AccessFact{}, false, nil
	}
	if err != nil {
		return AccessFact{}, false, err
	}
	return f, true, nil
}

// SaveAccessFact saves an answer of kind for repo (any case) and key, read
// at at. A newer answer already saved is kept, and so is the absence of
// one dropped at or after at (DropAccessFacts): a read that started
// before a webhook said the answer changed never brings it back.
func (db *DB) SaveAccessFact(ctx context.Context, kind, repo, key, value string, at time.Time) error {
	repo = strings.ToLower(repo)
	owner, _, ok := strings.Cut(repo, "/")
	if kind == "" || !ok {
		return errors.New("store: an access answer needs a kind and a repository")
	}
	_, err := db.pool.Exec(ctx, `INSERT INTO access_facts (kind, repo_key, key, value, read_at)
		SELECT $1, $2, $3, $4, $5
		WHERE NOT EXISTS (SELECT 1 FROM access_fact_drops
			WHERE kind = $1 AND scope IN ($2, $6) AND dropped_at >= $5)
		ON CONFLICT (kind, repo_key, key) DO UPDATE SET value = EXCLUDED.value, read_at = EXCLUDED.read_at
		WHERE access_facts.read_at <= EXCLUDED.read_at`,
		kind, repo, key, value, at.UTC(), owner+"/")
	return err
}

// DropAccessFacts deletes the saved answers of kinds for scope, a
// repository ("owner/name") or every repository of an owner ("owner/"),
// and notes the drop at at, so an answer read before at isn't saved again.
func (db *DB) DropAccessFacts(ctx context.Context, kinds []string, scope string, at time.Time) error {
	scope = strings.ToLower(scope)
	owner, name, ok := strings.Cut(scope, "/")
	if len(kinds) == 0 || !ok || owner == "" {
		return errors.New("store: dropping access answers needs kinds and a repository or an owner")
	}
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if name == "" {
		_, err = tx.Exec(ctx, `DELETE FROM access_facts WHERE kind = ANY($1) AND starts_with(repo_key, $2)`, kinds, scope)
	} else {
		_, err = tx.Exec(ctx, `DELETE FROM access_facts WHERE kind = ANY($1) AND repo_key = $2`, kinds, scope)
	}
	if err != nil {
		return err
	}
	for _, k := range kinds {
		if _, err := tx.Exec(ctx, `INSERT INTO access_fact_drops (kind, scope, dropped_at) VALUES ($1, $2, $3)
			ON CONFLICT (kind, scope) DO UPDATE SET dropped_at = GREATEST(access_fact_drops.dropped_at, EXCLUDED.dropped_at)`,
			k, scope, at.UTC()); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// PruneAccessFacts deletes the answers of kinds read before before, and
// those kinds' drops noted before it: neither is used once older than the
// longest backstop.
func (db *DB) PruneAccessFacts(ctx context.Context, kinds []string, before time.Time) error {
	if _, err := db.pool.Exec(ctx, `DELETE FROM access_facts WHERE kind = ANY($1) AND read_at < $2`, kinds, before.UTC()); err != nil {
		return err
	}
	_, err := db.pool.Exec(ctx, `DELETE FROM access_fact_drops WHERE kind = ANY($1) AND dropped_at < $2`, kinds, before.UTC())
	return err
}
