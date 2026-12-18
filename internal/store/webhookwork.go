package store

// Webhook work left for later (#4907; internal/web/webhookqueue.go): in
// requests mode a delivery does its work inside the request, and what its
// time budget leaves, and the follow-ups due later, are saved here, one
// row per repository and key, for the due-work job to run. A newer
// delivery replaces the row waiting under its key; each repository keeps
// at most a few (the oldest go first), and rows left too long are dropped.

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// MaxWebhookWorkRead caps the rows one DueWebhookWork call reads.
const MaxWebhookWorkRead = 500

// maxWebhookFacts caps one row's facts, so a row never holds a delivery's
// body by mistake.
const maxWebhookFacts = 16 << 10

// WebhookWork is one saved piece of webhook work: its repository (lower
// case), key, kind, the facts it reads (JSON), when it is due and when it
// was added. Version counts the times its key was saved: a run deletes
// the row only if no newer delivery replaced it meanwhile.
type WebhookWork struct {
	Repo    string
	Key     string
	Kind    string
	Facts   json.RawMessage
	Due     time.Time
	Added   time.Time
	Version int64
}

// SaveWebhookWork saves w, replacing the row waiting under its repository
// and key (the newer delivery says the most), and then drops the
// repository's oldest rows past most (most <= 0 keeps every row). It
// returns how many rows were dropped.
func (db *DB) SaveWebhookWork(ctx context.Context, w WebhookWork, most int) (dropped int64, err error) {
	repo := dueRepoKey(w.Repo)
	if repo == "" || w.Key == "" || w.Kind == "" {
		return 0, errors.New("webhook work: a row needs a repository, a key and a kind")
	}
	if w.Due.IsZero() || w.Added.IsZero() {
		return 0, errors.New("webhook work: a row needs its due and added times")
	}
	facts := w.Facts
	if len(facts) == 0 {
		facts = json.RawMessage(`{}`)
	}
	if len(facts) > maxWebhookFacts || !json.Valid(facts) {
		return 0, errors.New("webhook work: its facts aren't small JSON")
	}
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `INSERT INTO webhook_work (repo, key, kind, facts, due, added)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (repo, key) DO UPDATE SET kind = EXCLUDED.kind, facts = EXCLUDED.facts,
			due = EXCLUDED.due, added = EXCLUDED.added, version = webhook_work.version + 1`,
		repo, w.Key, w.Kind, string(facts), w.Due, w.Added); err != nil {
		return 0, err
	}
	if most > 0 {
		tag, err := tx.Exec(ctx, `DELETE FROM webhook_work WHERE repo = $1 AND key IN (
			SELECT key FROM webhook_work WHERE repo = $1 ORDER BY added DESC, key OFFSET $2)`, repo, most)
		if err != nil {
			return 0, err
		}
		dropped = tag.RowsAffected()
	}
	return dropped, tx.Commit(ctx)
}

// DueWebhookWork lists at most n rows due by now, the one due longest
// first. n is capped at MaxWebhookWorkRead.
func (db *DB) DueWebhookWork(ctx context.Context, now time.Time, n int) ([]WebhookWork, error) {
	if n <= 0 {
		return nil, nil
	}
	n = min(n, MaxWebhookWorkRead)
	rows, err := db.pool.Query(ctx, `SELECT `+webhookWorkColumns+` FROM webhook_work
		WHERE due <= $1 ORDER BY due, repo, key LIMIT $2`, now, n)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanWebhookWork)
}

// WebhookWorkOf is the row saved under repo and key; ok is false when
// there is none.
func (db *DB) WebhookWorkOf(ctx context.Context, repo, key string) (w WebhookWork, ok bool, err error) {
	rows, err := db.pool.Query(ctx, `SELECT `+webhookWorkColumns+` FROM webhook_work WHERE repo = $1 AND key = $2`, dueRepoKey(repo), key)
	if err != nil {
		return WebhookWork{}, false, err
	}
	w, err = pgx.CollectExactlyOneRow(rows, scanWebhookWork)
	if errors.Is(err, pgx.ErrNoRows) {
		return WebhookWork{}, false, nil
	}
	return w, err == nil, err
}

// DoneWebhookWork deletes the row under repo and key if it is still at
// version (a newer delivery that replaced it meanwhile keeps it, to run
// next); version 0 deletes it whatever its version, for work a newer
// delivery did itself. It says whether a row was deleted.
func (db *DB) DoneWebhookWork(ctx context.Context, repo, key string, version int64) (bool, error) {
	tag, err := db.pool.Exec(ctx, `DELETE FROM webhook_work WHERE repo = $1 AND key = $2 AND ($3 = 0 OR version = $3)`,
		dueRepoKey(repo), key, version)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// NextWebhookWork is when the next row is due; ok is false when none is
// saved.
func (db *DB) NextWebhookWork(ctx context.Context) (at time.Time, ok bool, err error) {
	var next *time.Time
	if err := db.pool.QueryRow(ctx, `SELECT min(due) FROM webhook_work`).Scan(&next); err != nil {
		return time.Time{}, false, err
	}
	if next == nil {
		return time.Time{}, false, nil
	}
	return next.UTC(), true, nil
}

// DropOldWebhookWork deletes the rows added before before: work left that
// long is stale (the next event about it reads afresh). It returns how
// many it deleted.
func (db *DB) DropOldWebhookWork(ctx context.Context, before time.Time) (int64, error) {
	tag, err := db.pool.Exec(ctx, `DELETE FROM webhook_work WHERE added < $1`, before)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

const webhookWorkColumns = `repo, key, kind, facts, due, added, version`

func scanWebhookWork(row pgx.CollectableRow) (WebhookWork, error) {
	var w WebhookWork
	var facts []byte
	if err := row.Scan(&w.Repo, &w.Key, &w.Kind, &facts, &w.Due, &w.Added, &w.Version); err != nil {
		return WebhookWork{}, err
	}
	w.Facts = json.RawMessage(facts)
	w.Due, w.Added = w.Due.UTC(), w.Added.UTC()
	return w, nil
}
