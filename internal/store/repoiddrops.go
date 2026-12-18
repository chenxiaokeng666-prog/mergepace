package store

import (
	"context"
	"time"
)

// Repository names and IDs dropped by webhooks, shared between server
// copies (#3163; github.RepoIDDropStore). A webhook reaches one copy; the
// others read the rows written since their last read every few seconds and
// forget the same kept IDs.

// RepoIDDrop is one dropped name or ID on a code host.
type RepoIDDrop struct {
	Seq  int64
	Name string // owner/name, or ""
	ID   string // the repository's ID, or ""
	At   time.Time
}

// MaxRepoIDDrops bounds the rows kept across code hosts; the oldest go
// first. Rows only come from signed webhook deliveries and live about an
// hour, so this is far above what a server sees.
const MaxRepoIDDrops = 200000

// repoIDDropsBatch is the most rows one statement writes.
const repoIDDropsBatch = 1000

// AddRepoIDDrops writes drops for host.
func (db *DB) AddRepoIDDrops(ctx context.Context, host string, drops []RepoIDDrop) error {
	wrote := false
	for len(drops) > 0 {
		n := min(len(drops), repoIDDropsBatch)
		names, ids, ats := make([]string, n), make([]string, n), make([]time.Time, n)
		for i, d := range drops[:n] {
			names[i], ids[i], ats[i] = d.Name, d.ID, d.At.UTC()
		}
		if _, err := db.pool.Exec(ctx, `INSERT INTO repo_id_drops (host, name, repo_id, at)
			SELECT $1, n, i, a FROM unnest($2::text[], $3::text[], $4::timestamptz[]) WITH ORDINALITY AS u(n, i, a, o)
			ORDER BY o`, host, names, ids, ats); err != nil {
			return err
		}
		drops = drops[n:]
		wrote = true
	}
	if wrote {
		// The other copies read the drops when told; a lost notice is made
		// up by their backstop read.
		if err := db.NotifyChanged(ctx, ChangedRepoIDs); err != nil {
			return err
		}
	}
	return nil
}

// RepoIDDropsSince returns host's drops with at at or after since and seq
// after afterSeq, at most max, by seq.
func (db *DB) RepoIDDropsSince(ctx context.Context, host string, since time.Time, afterSeq int64, max int) ([]RepoIDDrop, error) {
	rows, err := db.pool.Query(ctx, `SELECT seq, name, repo_id, at FROM repo_id_drops
		WHERE host = $1 AND at >= $2 AND seq > $3 ORDER BY seq LIMIT $4`, host, since.UTC(), afterSeq, max)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RepoIDDrop
	for rows.Next() {
		var d RepoIDDrop
		if err := rows.Scan(&d.Seq, &d.Name, &d.ID, &d.At); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// DeleteRepoIDDropsBefore deletes the drops (every code host's) with at
// before before, and the oldest beyond MaxRepoIDDrops.
func (db *DB) DeleteRepoIDDropsBefore(ctx context.Context, before time.Time) error {
	if _, err := db.pool.Exec(ctx, `DELETE FROM repo_id_drops WHERE at < $1`, before.UTC()); err != nil {
		return err
	}
	_, err := db.pool.Exec(ctx, `DELETE FROM repo_id_drops WHERE seq <= (
		SELECT seq FROM repo_id_drops ORDER BY seq DESC OFFSET $1 LIMIT 1)`, MaxRepoIDDrops)
	return err
}
