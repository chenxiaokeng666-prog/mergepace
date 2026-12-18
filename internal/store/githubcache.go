package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// GitHub's answers kept for conditional requests across server copies and
// restarts (#3162).
//
// Each copy keeps the ETags and bodies of its GitHub reads in memory; the
// same answers are written here behind the requests, so a new copy asks
// with If-None-Match from the start and serves GitHub's 304 from the
// stored body. A row is keyed by the API address, the installation and
// the request path; it holds the ETag and the body, never a request
// header. The writer deletes the rows unused for a while and keeps the
// table within its bounds, least recently used first.

// GitHubAnswer is one stored answer.
type GitHubAnswer struct {
	// API is the GitHub API address; Installation the installation the
	// request was made with; Path the request path with its query.
	API, Installation, Path string
	// ETag and Body are GitHub's answer (empty in a use only).
	ETag string
	Body []byte
	// Saved is when the answer came; Used when it was last used.
	Saved, Used time.Time
}

// GitHubCacheBounds are the limits SaveGitHubAnswers keeps the table in.
type GitHubCacheBounds struct {
	// Rows and Bytes are the most rows and bytes of bodies kept.
	Rows, Bytes int
	// Unused is how long a row nobody used is kept.
	Unused time.Duration
}

// githubCacheBatchRows and githubCacheBatchBytes bound one statement.
const (
	githubCacheBatchRows  = 200
	githubCacheBatchBytes = 8 << 20
)

// GitHubAnswer returns the answer stored for api, installation and path;
// ok is false when there is none.
func (db *DB) GitHubAnswer(ctx context.Context, api, installation, path string) (etag string, body []byte, ok bool, err error) {
	err = db.pool.QueryRow(ctx, `SELECT etag, body FROM github_cache
		WHERE api = $1 AND installation = $2 AND path = $3`, api, installation, path).Scan(&etag, &body)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, false, nil
	}
	if err != nil {
		return "", nil, false, err
	}
	return etag, body, true, nil
}

// SaveGitHubAnswers writes put (replacing a stored answer for the same key
// unless it came later), notes the uses in used (only their key and Used
// are read), then deletes the rows unused since now minus b.Unused and
// those past b.Rows or b.Bytes, least recently used first.
func (db *DB) SaveGitHubAnswers(ctx context.Context, put, used []GitHubAnswer, now time.Time, b GitHubCacheBounds) error {
	var apis, insts, paths, etags []string
	var bodies [][]byte
	var saved, usedAt []time.Time
	size := 0
	flush := func() error {
		if len(apis) == 0 {
			return nil
		}
		_, err := db.pool.Exec(ctx, `INSERT INTO github_cache (api, installation, path, etag, body, size, saved, used)
			SELECT a, i, p, e, b, octet_length(b), s, u
			FROM unnest($1::text[], $2::text[], $3::text[], $4::text[], $5::bytea[], $6::timestamptz[], $7::timestamptz[]) AS x(a, i, p, e, b, s, u)
			ON CONFLICT (api, installation, path) DO UPDATE SET
				etag = EXCLUDED.etag, body = EXCLUDED.body, size = EXCLUDED.size, saved = EXCLUDED.saved,
				used = GREATEST(github_cache.used, EXCLUDED.used)
			WHERE github_cache.saved <= EXCLUDED.saved`,
			apis, insts, paths, etags, bodies, saved, usedAt)
		apis, insts, paths, etags, bodies, saved, usedAt = apis[:0], insts[:0], paths[:0], etags[:0], bodies[:0], saved[:0], usedAt[:0]
		size = 0
		return err
	}
	for _, a := range put {
		if a.ETag == "" || (b.Bytes > 0 && len(a.Body) > b.Bytes) {
			continue
		}
		if len(apis) > 0 && (len(apis) >= githubCacheBatchRows || size+len(a.Body) > githubCacheBatchBytes) {
			if err := flush(); err != nil {
				return err
			}
		}
		body := a.Body
		if body == nil {
			body = []byte{}
		}
		apis, insts, paths, etags = append(apis, a.API), append(insts, a.Installation), append(paths, a.Path), append(etags, a.ETag)
		bodies, saved, usedAt = append(bodies, body), append(saved, a.Saved.UTC()), append(usedAt, a.Used.UTC())
		size += len(body)
	}
	if err := flush(); err != nil {
		return err
	}
	for len(used) > 0 {
		n := min(len(used), 1000)
		for _, a := range used[:n] {
			apis, insts, paths, usedAt = append(apis, a.API), append(insts, a.Installation), append(paths, a.Path), append(usedAt, a.Used.UTC())
		}
		used = used[n:]
		_, err := db.pool.Exec(ctx, `UPDATE github_cache g SET used = GREATEST(g.used, x.u)
			FROM unnest($1::text[], $2::text[], $3::text[], $4::timestamptz[]) AS x(a, i, p, u)
			WHERE g.api = x.a AND g.installation = x.i AND g.path = x.p`, apis, insts, paths, usedAt)
		apis, insts, paths, usedAt = apis[:0], insts[:0], paths[:0], usedAt[:0]
		if err != nil {
			return err
		}
	}
	if b.Unused > 0 {
		if _, err := db.pool.Exec(ctx, `DELETE FROM github_cache WHERE used < $1`, now.Add(-b.Unused).UTC()); err != nil {
			return err
		}
	}
	if b.Rows > 0 || b.Bytes > 0 {
		rows, bytes := int64(b.Rows), int64(b.Bytes)
		if rows <= 0 {
			rows = 1 << 62
		}
		if bytes <= 0 {
			bytes = 1 << 62
		}
		// The most recently used rows are kept while they fit both bounds.
		if _, err := db.pool.Exec(ctx, `DELETE FROM github_cache g USING (
				SELECT api, installation, path,
					row_number() OVER w AS n, sum(size) OVER w AS b
				FROM github_cache
				WINDOW w AS (ORDER BY used DESC, saved DESC, api, installation, path)
			) s
			WHERE g.api = s.api AND g.installation = s.installation AND g.path = s.path
				AND (s.n > $1 OR s.b > $2)`, rows, bytes); err != nil {
			return err
		}
	}
	return nil
}
