package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Answers about a commit the code host gave, saved behind the code host
// client's memory (#3509), so a restart, a deploy or another server copy
// doesn't ask again. A row is keyed by the API address, the repository (in
// lower case: code host names aren't case-sensitive), the kind of answer
// and the commits it is about; Body is the answer as the client wrote it.
// Which answers may be saved and how long one stands is the client's
// decision (internal/github's commitcache.go): this table only keeps them,
// within its bounds.

// CommitFact is one saved answer.
type CommitFact struct {
	// API is the code host's API address; Repo the repository as
	// owner/name; Kind the kind of answer; Key the commits (and pull
	// request) it is about.
	API, Repo, Kind, Key string
	Body                 []byte
	// Saved is when the code host gave the answer.
	Saved time.Time
}

// CommitFactBounds are the limits PruneCommitFacts keeps the table in.
type CommitFactBounds struct {
	// Rows and Bytes are the most rows and bytes of bodies kept.
	Rows, Bytes int
	// Unused is how long a row nobody read or saved is kept.
	Unused time.Duration
}

// CommitFact returns the answer saved for api, repo, kind and key and
// notes now as its last use; ok is false when there is none.
func (db *DB) CommitFact(ctx context.Context, api, repo, kind, key string, now time.Time) (f CommitFact, ok bool, err error) {
	f = CommitFact{API: api, Repo: repo, Kind: kind, Key: key}
	err = db.pool.QueryRow(ctx, `UPDATE commit_facts SET used = GREATEST(used, $5)
		WHERE api = $1 AND repo = $2 AND kind = $3 AND key = $4
		RETURNING body, saved`, api, strings.ToLower(repo), kind, key, now.UTC()).Scan(&f.Body, &f.Saved)
	if errors.Is(err, pgx.ErrNoRows) {
		return CommitFact{}, false, nil
	}
	if err != nil {
		return CommitFact{}, false, err
	}
	return f, true, nil
}

// SaveCommitFact saves f, replacing a saved answer for the same key unless
// that one came later (another copy's, read after f), and notes now as its
// last use.
func (db *DB) SaveCommitFact(ctx context.Context, f CommitFact, now time.Time) error {
	body := f.Body
	if body == nil {
		body = []byte{}
	}
	_, err := db.pool.Exec(ctx, `INSERT INTO commit_facts (api, repo, kind, key, body, size, saved, used)
		VALUES ($1, $2, $3, $4, $5::bytea, octet_length($5::bytea), $6, $7)
		ON CONFLICT (repo, api, kind, key) DO UPDATE SET
			body = EXCLUDED.body, size = EXCLUDED.size, saved = EXCLUDED.saved,
			used = GREATEST(commit_facts.used, EXCLUDED.used)
		WHERE commit_facts.saved <= EXCLUDED.saved`,
		f.API, strings.ToLower(f.Repo), f.Kind, f.Key, body, f.Saved.UTC(), now.UTC())
	return err
}

// PruneCommitFacts deletes the rows unused since now minus b.Unused, then
// those past b.Rows or b.Bytes, least recently used first.
func (db *DB) PruneCommitFacts(ctx context.Context, now time.Time, b CommitFactBounds) error {
	if b.Unused > 0 {
		if _, err := db.pool.Exec(ctx, `DELETE FROM commit_facts WHERE used < $1`, now.Add(-b.Unused).UTC()); err != nil {
			return err
		}
	}
	if b.Rows <= 0 && b.Bytes <= 0 {
		return nil
	}
	rows, bytes := int64(b.Rows), int64(b.Bytes)
	if rows <= 0 {
		rows = 1 << 62
	}
	if bytes <= 0 {
		bytes = 1 << 62
	}
	// The most recently used rows are kept while they fit both bounds.
	_, err := db.pool.Exec(ctx, `DELETE FROM commit_facts c USING (
			SELECT api, repo, kind, key,
				row_number() OVER w AS n, sum(size) OVER w AS b
			FROM commit_facts
			WINDOW w AS (ORDER BY used DESC, saved DESC, api, repo, kind, key)
		) s
		WHERE c.api = s.api AND c.repo = s.repo AND c.kind = s.kind AND c.key = s.key
			AND (s.n > $1 OR s.b > $2)`, rows, bytes)
	return err
}
