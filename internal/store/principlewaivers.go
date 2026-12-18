package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/mergepace/mergepace/internal/wording"
)

// Limits of the saved principle waivers (principle_waivers).
const (
	// maxPrincipleWaiverRows bounds the waivers kept per repository: past
	// it the oldest go, and their heads are blocked again (fail closed).
	maxPrincipleWaiverRows = 2000
	// MaxPrincipleWaivers is the most waivers one head's read returns.
	MaxPrincipleWaivers = 200
	// maxWaiverText bounds a waiver's principle id and login, in bytes.
	maxWaiverText = 200
)

// PrincipleWaiver is "Let it merge" on one principle for one head of one
// pull request (#3741): who gave it (their login, and account ID when
// known) and when.
type PrincipleWaiver struct {
	Repo      string
	PR        int
	Head      string
	Principle string
	ByLogin   string
	ByID      int64
	At        time.Time
}

// SavePrincipleWaiver keeps w, so every server copy and a restart see it
// (PrincipleWaivers). saved is false when the same waiver was already kept
// (given before, by anyone): the first one stays. The pull request's
// waivers on other heads given before w.At are dropped (a newer head is
// checked again, so they cover nothing now), and past the per-repository
// cap the oldest go.
func (db *DB) SavePrincipleWaiver(ctx context.Context, w PrincipleWaiver) (saved bool, err error) {
	if w.Repo == "" || w.PR <= 0 || w.Head == "" || w.Principle == "" || w.At.IsZero() {
		return false, errors.New("store: a waiver needs a repository, a pull request, its head, a principle and a time")
	}
	if len(w.Principle) > maxWaiverText {
		return false, errors.New("store: a waiver's principle id is too long")
	}
	repo, head := strings.ToLower(w.Repo), strings.ToLower(w.Head)
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `INSERT INTO principle_waivers (repo, pr, head, principle, by_login, by_id, at)
		VALUES ($1, $2, $3, $4, $5, $6, $7) ON CONFLICT (repo, pr, head, principle) DO NOTHING`,
		repo, w.PR, head, w.Principle, wording.Clip(w.ByLogin, maxWaiverText), w.ByID, w.At.UTC())
	if err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM principle_waivers WHERE repo = $1 AND pr = $2 AND head <> $3 AND at <= $4`,
		repo, w.PR, head, w.At.UTC()); err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM principle_waivers WHERE (repo, pr, head, principle) IN (
			SELECT repo, pr, head, principle FROM principle_waivers WHERE repo = $1
			ORDER BY at DESC, pr DESC, head, principle OFFSET $2)`, repo, maxPrincipleWaiverRows); err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// PrincipleWaivers returns the waivers kept for head, pull request pr's
// head commit in repo, oldest first (at most MaxPrincipleWaivers).
func (db *DB) PrincipleWaivers(ctx context.Context, repo string, pr int, head string) ([]PrincipleWaiver, error) {
	rows, err := db.pool.Query(ctx, `SELECT repo, pr, head, principle, by_login, by_id, at FROM principle_waivers
		WHERE repo = $1 AND pr = $2 AND head = $3 ORDER BY at, principle LIMIT $4`,
		strings.ToLower(repo), pr, strings.ToLower(head), MaxPrincipleWaivers)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PrincipleWaiver
	for rows.Next() {
		var w PrincipleWaiver
		if err := rows.Scan(&w.Repo, &w.PR, &w.Head, &w.Principle, &w.ByLogin, &w.ByID, &w.At); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}
