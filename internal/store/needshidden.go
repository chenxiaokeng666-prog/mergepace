package store

// Hidden Needs you items (#5656; migration 0166_needs_you_hidden.sql says
// what each column holds): what a person answered "Not these" (or the like)
// on a Needs you row, kept per repository, kind and key, so the row doesn't
// come back for the same thing after a restart or on another server copy.

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

// Limits of the hidden items.
const (
	// NeedsYouHiddenMax is the most keys kept per repository and kind:
	// past it the oldest go.
	NeedsYouHiddenMax = 1000
	// NeedsYouHiddenKeyMax is the longest key, in bytes, and
	// needsYouHiddenKindMax the longest kind.
	NeedsYouHiddenKeyMax  = 300
	needsYouHiddenKindMax = 40
	// needsYouHiddenByMax bounds who hid it.
	needsYouHiddenByMax = 100
)

// needsYouHiddenLock is the advisory lock (in a transaction) of one
// repository's hidden items of one kind, so the cap holds when two hides
// run at once.
const needsYouHiddenLock = `SELECT pg_advisory_xact_lock(hashtextextended('needs_you_hidden:' || $1 || ':' || $2, 0))`

// HideNeedsYou keeps keys as hidden for repo's Needs you row kind, by who,
// at at. A key hidden already keeps its first who and when. Past
// NeedsYouHiddenMax for repo and kind the oldest go. A kind, key or who out
// of bounds is refused, and nothing is kept.
func (db *DB) HideNeedsYou(ctx context.Context, repo, kind string, keys []string, by string, at time.Time) error {
	switch {
	case repo == "":
		return errors.New("store: hiding a Needs you item needs a repository")
	case kind == "" || len(kind) > needsYouHiddenKindMax:
		return errors.New("store: a hidden Needs you item needs a kind of 1 to 40 bytes")
	case len(keys) == 0 || len(keys) > NeedsYouHiddenMax:
		return errors.New("store: hiding Needs you items needs 1 to 1,000 keys")
	case len(by) > needsYouHiddenByMax:
		return errors.New("store: who hid a Needs you item is too long")
	case at.IsZero():
		return errors.New("store: a hidden Needs you item needs the time it was hidden")
	}
	for _, k := range keys {
		if k == "" || len(k) > NeedsYouHiddenKeyMax || !utf8.ValidString(k) {
			return errors.New("store: a hidden Needs you item's key must be 1 to 300 bytes")
		}
	}
	repo = strings.ToLower(repo)
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, needsYouHiddenLock, repo, kind); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO needs_you_hidden (repo, kind, key, by_login, at)
		SELECT $1, $2, k, $4, $5 FROM unnest($3::text[]) AS k
		ON CONFLICT (repo, kind, key) DO NOTHING`, repo, kind, keys, by, at.UTC()); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM needs_you_hidden WHERE (repo, kind, key) IN (
			SELECT repo, kind, key FROM needs_you_hidden WHERE repo = $1 AND kind = $2
			ORDER BY at DESC, key OFFSET $3)`, repo, kind, NeedsYouHiddenMax); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// NeedsYouHidden returns the keys hidden for repo's Needs you row kind
// (at most NeedsYouHiddenMax), newest first.
func (db *DB) NeedsYouHidden(ctx context.Context, repo, kind string) ([]string, error) {
	rows, err := db.pool.Query(ctx, `SELECT key FROM needs_you_hidden WHERE repo = $1 AND kind = $2
		ORDER BY at DESC, key LIMIT $3`, strings.ToLower(repo), kind, NeedsYouHiddenMax)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}
