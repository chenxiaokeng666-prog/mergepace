package store

import (
	"context"
	"io/fs"
	"testing"
	"time"
)

// TestUsageBucketsOldNamesMigration: migration 0097 moves the buckets
// still kept under a repository's old name as 0096 does, but counts a name
// a launcher or a repository's connection uses now as in use too (#3011):
// another repository that has the old name now and only a launcher (or a
// connection) keeps its buckets under that name, so its budget doesn't
// count less.
func TestUsageBucketsOldNamesMigration(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	at := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.pool.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	addRepo(t, db, "acme/web", "7") // was acme/app, acme/api and acme/cli
	// Another repository has the name acme/api now, with only a launcher;
	// another acme/cli, with only a connection.
	exec(`INSERT INTO launchers (id, repo, kind, role, url, secret, created, host, repo_id) VALUES
		('l-1', 'Acme/API', 'webhook', 'builder', 'https://example.com/hook', '\x00', $1, 'github.com', '12')`, at)
	exec(`INSERT INTO connections (id, level, level_id, integration, repo, added_by, at, changed)
		VALUES ('c-1', 'repo', 'github.com:13', 'webhook', 'acme/cli', 'octo', $1, $1)`, at)
	exec(`INSERT INTO usage_reservations (repo, start_id, kind, high_end, created, released_at, repo_key) VALUES
		('acme/app', 's-1', 'task', 10, $1, $1, 'github.com:7'),
		('acme/api', 's-2', 'task', 10, $1, $1, 'github.com:7'),
		('acme/cli', 's-3', 'task', 10, $1, $1, 'github.com:7')`, at)
	exec(`INSERT INTO usage_buckets (level_kind, level_key, tier, bucket, reported, assumed) VALUES
		('repo', 'acme/app', '', $1, 10, 1), ('repo', 'github.com:7', '', $1, 5, 0),
		('repo', 'acme/api', '', $1, 4, 0), ('repo', 'acme/cli', '', $1, 3, 0)`, at)
	sql, err := fs.ReadFile(migrations, "migrations/0097_usage_buckets_old_names_levels.sql")
	if err != nil {
		t.Fatal(err)
	}
	for run := range 2 { // run again, it changes nothing
		if _, err := db.pool.Exec(ctx, string(sql)); err != nil {
			t.Fatal(err)
		}
		if rep, as := bucketSum(t, db, BudgetRepo, "github.com:7"); rep != 15 || as != 1 {
			t.Errorf("run %d, under the key: %v reported, %v assumed; want 15 and 1", run, rep, as)
		}
		for name, want := range map[string]float64{"acme/app": 0, "acme/api": 4, "acme/cli": 3} {
			if rep, _ := bucketSum(t, db, BudgetRepo, name); rep != want {
				t.Errorf("run %d, under %s: %v, want %v", run, name, rep, want)
			}
		}
	}
}
