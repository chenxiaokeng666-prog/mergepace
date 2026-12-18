package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mergepace/mergepace/internal/wording"
)

// Limits of the saved principle results (principle_results).
const (
	// maxPrincipleResultRows bounds the heads kept per repository: past it
	// the oldest go first, and their pull requests are checked again.
	maxPrincipleResultRows = 2000
	// MaxPrincipleResults is the most results one head keeps; a save with
	// more is refused (the caller then decides again next time).
	MaxPrincipleResults = 200
	// maxPrincipleText bounds a result's reason and file, in bytes.
	maxPrincipleText = 1000
)

// PrincipleResult is one rule-checked principle's result on a head: the
// principle's id, its result (pass, fail or not_touched), why, and the
// file and line it points at. It never holds the diff or an added line's
// text: the reason is the check's own (internal/principles), which never
// quotes one.
type PrincipleResult struct {
	ID     string `json:"id"`
	Result string `json:"result"`
	Reason string `json:"reason,omitempty"`
	File   string `json:"file,omitempty"`
	Line   int    `json:"line,omitempty"`
}

// SavePrincipleResults saves results, decided at at under version (the
// principles in force), for head, pull request pr's head commit in repo,
// so every server copy, and the same one after a restart, shows them
// without reading the head again (PrincipleResults). A save for the same
// head replaces the earlier one; the pull request's other heads saved
// before at are dropped (a newer push made them stale), and past the
// per-repository cap the oldest heads go.
func (db *DB) SavePrincipleResults(ctx context.Context, repo string, pr int, head, version string, results []PrincipleResult, at time.Time) error {
	return db.saveHeadResults(ctx, "principle_results", repo, pr, head, version, results, at)
}

// headResultTables is the tables saveHeadResults and headResults may use:
// one row per repository, pull request and head, with columns principles
// (the version), results (jsonb) and saved_at.
var headResultTables = map[string]bool{"principle_results": true, "principle_review_answers": true}

// saveHeadResults is SavePrincipleResults on table, one of
// headResultTables.
func (db *DB) saveHeadResults(ctx context.Context, table, repo string, pr int, head, version string, results []PrincipleResult, at time.Time) error {
	if !headResultTables[table] {
		return errors.New("store: unknown principle results table")
	}
	if repo == "" || pr <= 0 || head == "" || version == "" {
		return errors.New("store: principle results need a repository, a pull request, its head and the principles' version")
	}
	if len(results) > MaxPrincipleResults {
		return errors.New("store: too many principle results for one head")
	}
	kept := make([]PrincipleResult, len(results))
	for i, r := range results {
		r.Reason, r.File = wording.Clip(r.Reason, maxPrincipleText), wording.Clip(r.File, maxPrincipleText)
		kept[i] = r
	}
	body, err := json.Marshal(kept)
	if err != nil {
		return err
	}
	repo, head = strings.ToLower(repo), strings.ToLower(head)
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `INSERT INTO `+table+` (repo, pr, head, principles, results, saved_at)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (repo, pr, head) DO UPDATE SET principles = EXCLUDED.principles, results = EXCLUDED.results, saved_at = EXCLUDED.saved_at`,
		repo, pr, head, version, body, at.UTC()); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE repo = $1 AND pr = $2 AND head <> $3 AND saved_at <= $4`,
		repo, pr, head, at.UTC()); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE (repo, pr, head) IN (
			SELECT repo, pr, head FROM `+table+` WHERE repo = $1 ORDER BY saved_at DESC, pr DESC, head OFFSET $2)`,
		repo, maxPrincipleResultRows); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// PrincipleResults returns the results saved for head, pull request pr's
// head commit in repo, and the version of the principles they were decided
// under; ok is false when none are saved.
func (db *DB) PrincipleResults(ctx context.Context, repo string, pr int, head string) (version string, results []PrincipleResult, ok bool, err error) {
	return db.headResults(ctx, "principle_results", repo, pr, head)
}

// headResults is PrincipleResults on table, one of headResultTables.
func (db *DB) headResults(ctx context.Context, table, repo string, pr int, head string) (version string, results []PrincipleResult, ok bool, err error) {
	if !headResultTables[table] {
		return "", nil, false, errors.New("store: unknown principle results table")
	}
	var body []byte
	err = db.pool.QueryRow(ctx, `SELECT principles, results FROM `+table+` WHERE repo = $1 AND pr = $2 AND head = $3`,
		strings.ToLower(repo), pr, strings.ToLower(head)).Scan(&version, &body)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, false, nil
	}
	if err != nil {
		return "", nil, false, err
	}
	if err := json.Unmarshal(body, &results); err != nil {
		return "", nil, false, errors.New("store: saved principle results can't be read")
	}
	return version, results, true, nil
}
