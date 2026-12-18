package store

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// SnapshotPart is one part of a repository's router snapshot (#3698;
// internal/route, savedsnapshot.go): what the router read from the git
// host for it, encoded by the router, and when it was read. Data nil is a
// drop: a webhook changed the part at ReadAt, so no copy may use what was
// saved for it before.
type SnapshotPart struct {
	Repo   string
	Part   string
	ReadAt time.Time
	Data   []byte
}

// snapshotDropSkew is added to a drop's time, so a read whose time comes
// from a server clock a little ahead of the dropping copy's still counts
// as made before the drop (fail closed): it isn't saved, and the next copy
// reads the part again.
const snapshotDropSkew = 5 * time.Second

// SnapshotParts returns repo's saved snapshot parts read after since, not
// dropped since: at most one per part.
func (db *DB) SnapshotParts(ctx context.Context, repo string, since time.Time) ([]SnapshotPart, error) {
	rows, err := db.pool.Query(ctx, `SELECT repo, part, read_at, data FROM router_snapshots
		WHERE repo = $1 AND data IS NOT NULL AND read_at > $2 ORDER BY part`,
		strings.ToLower(repo), since.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SnapshotPart
	for rows.Next() {
		var p SnapshotPart
		if err := rows.Scan(&p.Repo, &p.Part, &p.ReadAt, &p.Data); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// WriteSnapshotParts saves and drops snapshot parts in one transaction,
// in the order of their repository and part (so two copies writing the
// same rows never wait on each other in a circle). A save replaces only an
// older read or drop: a read made at or before the part's drop
// (snapshotDropSkew included) is left out. A drop always applies. Then it
// deletes the rows older than keep before the newest time written and,
// past most rows, the oldest, skipping rows another writer holds (they go
// on a later write).
func (db *DB) WriteSnapshotParts(ctx context.Context, parts []SnapshotPart, keep time.Duration, most int) error {
	if len(parts) == 0 {
		return nil
	}
	if keep <= 0 || most <= 0 {
		return errors.New("store: saved snapshot parts need how long they are kept and a cap")
	}
	parts = slices.Clone(parts)
	for i, p := range parts {
		if p.Repo == "" || p.Part == "" || p.ReadAt.IsZero() {
			return errors.New("store: a saved snapshot part needs a repository, its part and when it was read")
		}
		parts[i].Repo = strings.ToLower(p.Repo)
	}
	slices.SortStableFunc(parts, func(a, b SnapshotPart) int {
		return cmp.Or(strings.Compare(a.Repo, b.Repo), strings.Compare(a.Part, b.Part))
	})
	var newest time.Time
	b := &pgx.Batch{}
	for _, p := range parts {
		if p.ReadAt.After(newest) {
			newest = p.ReadAt
		}
		if p.Data == nil {
			b.Queue(`INSERT INTO router_snapshots AS s (repo, part, read_at, data)
				VALUES ($1, $2, $3::timestamptz + $4::float8 * interval '1 second', NULL)
				ON CONFLICT (repo, part) DO UPDATE SET data = NULL, read_at = GREATEST(s.read_at, EXCLUDED.read_at)`,
				p.Repo, p.Part, p.ReadAt.UTC(), snapshotDropSkew.Seconds())
			continue
		}
		b.Queue(`INSERT INTO router_snapshots AS s (repo, part, read_at, data) VALUES ($1, $2, $3, $4)
			ON CONFLICT (repo, part) DO UPDATE SET read_at = EXCLUDED.read_at, data = EXCLUDED.data
			WHERE EXCLUDED.read_at > s.read_at`, p.Repo, p.Part, p.ReadAt.UTC(), p.Data)
	}
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := tx.SendBatch(ctx, b).Close(); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	if _, err := db.pool.Exec(ctx, `DELETE FROM router_snapshots WHERE (repo, part) IN (
			SELECT repo, part FROM router_snapshots WHERE read_at < $1
			ORDER BY repo, part FOR UPDATE SKIP LOCKED)`, newest.Add(-keep).UTC()); err != nil {
		return err
	}
	_, err = db.pool.Exec(ctx, `DELETE FROM router_snapshots WHERE (repo, part) IN (
			SELECT repo, part FROM (SELECT repo, part FROM router_snapshots
				ORDER BY read_at DESC, repo, part OFFSET $1) old
			ORDER BY repo, part FOR UPDATE SKIP LOCKED)`, most)
	return err
}

// DeleteSnapshotParts deletes the saved snapshot parts of repos (any
// case), the app removed from them.
func (db *DB) DeleteSnapshotParts(ctx context.Context, repos []string) error {
	keys := make([]string, 0, len(repos))
	for _, r := range repos {
		if r != "" {
			keys = append(keys, strings.ToLower(r))
		}
	}
	if len(keys) == 0 {
		return nil
	}
	slices.Sort(keys)
	_, err := db.pool.Exec(ctx, `DELETE FROM router_snapshots WHERE (repo, part) IN (
			SELECT repo, part FROM router_snapshots WHERE repo = ANY($1)
			ORDER BY repo, part FOR UPDATE SKIP LOCKED)`, keys)
	return err
}

// Each person's last list of repositories (#6276; migrations/
// 0181_home_list_snapshots.sql), keyed by their account, so a new sign-in,
// a deploy or another server copy shows All repositories at once from it.
// It only draws pages: access is always checked again.

// RepoListsKeep is how long a saved list may stand in for the person's
// list, and how long it is kept: an older one is never shown, and the
// cleanup deletes it.
const RepoListsKeep = 7 * 24 * time.Hour

// RepoListMost bounds the repositories one saved list keeps.
const RepoListMost = 5000

// SaveRepoList keeps key's list read at readAt, replacing the list saved
// before unless that was read later (another copy's newer read stays).
// An empty list is kept too: the person has no repository now.
func (db *DB) SaveRepoList(ctx context.Context, key string, repos []string, readAt time.Time) error {
	if key == "" || readAt.IsZero() {
		return errors.New("store: a saved repository list needs whose it is and when it was read")
	}
	if len(repos) > RepoListMost {
		return errors.New("store: repository list too long to keep")
	}
	if repos == nil {
		repos = []string{}
	}
	_, err := db.pool.Exec(ctx, `INSERT INTO home_lists (account_key, repos, read_at) VALUES ($1, $2, $3)
		ON CONFLICT (account_key) DO UPDATE SET repos = EXCLUDED.repos, read_at = EXCLUDED.read_at
		WHERE home_lists.read_at <= EXCLUDED.read_at`, key, repos, readAt.UTC())
	return err
}

// RepoList is key's saved list and when it was read; found is false when
// none is saved.
func (db *DB) RepoList(ctx context.Context, key string) (repos []string, readAt time.Time, found bool, err error) {
	err = db.pool.QueryRow(ctx, `SELECT repos, read_at FROM home_lists WHERE account_key = $1`, key).Scan(&repos, &readAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, time.Time{}, false, nil
	}
	if err != nil {
		return nil, time.Time{}, false, err
	}
	return repos, readAt, true, nil
}

// DeleteRepoList deletes key's saved list (the person signed out).
func (db *DB) DeleteRepoList(ctx context.Context, key string) error {
	_, err := db.pool.Exec(ctx, `DELETE FROM home_lists WHERE account_key = $1`, key)
	return err
}

// DeleteOldRepoLists deletes the lists read before before.
func (db *DB) DeleteOldRepoLists(ctx context.Context, before time.Time) (int64, error) {
	tag, err := db.pool.Exec(ctx, `DELETE FROM home_lists WHERE read_at < $1`, before.UTC())
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}
