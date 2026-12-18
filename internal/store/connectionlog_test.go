package store

import (
	"context"
	"testing"
	"time"
)

// A quiet organization's rows older than 90 days go (in batches), its newer
// rows and its count stay right, and another organization is untouched.
func TestDeleteOldConnectionLog(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)
	add := func(org string, n int, at time.Time) {
		t.Helper()
		if _, err := db.pool.Exec(ctx, `INSERT INTO connection_log (org, connection_id, integration, at, caller, method, write, outcome)
			SELECT $1, 'c-1', 'fake', $3, 'page', 'GET', false, 'ok' FROM generate_series(1, $2)`, org, n, at); err != nil {
			t.Fatal(err)
		}
		if _, err := db.pool.Exec(ctx, `INSERT INTO connection_log_counts (org, n) VALUES ($1, $2)
			ON CONFLICT (org) DO UPDATE SET n = connection_log_counts.n + $2`, org, n); err != nil {
			t.Fatal(err)
		}
	}
	old := now.Add(-ConnectionLogKeep - time.Hour)
	add("quiet", 2*connectionLogPrune+7, old) // more than two batches
	add("quiet", 5, now.Add(-ConnectionLogKeep+time.Hour))
	add("busy", 3, now.Add(-time.Hour))
	add("gone", 4, old)

	gone, err := db.DeleteOldConnectionLog(ctx, now)
	if err != nil || gone != 2*connectionLogPrune+7+4 {
		t.Fatalf("deleted %d, %v", gone, err)
	}
	for org, want := range map[string]int64{"quiet": 5, "busy": 3, "gone": 0} {
		var rows, n int64
		if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM connection_log WHERE org = $1`, org).Scan(&rows); err != nil {
			t.Fatal(err)
		}
		if err := db.pool.QueryRow(ctx, `SELECT n FROM connection_log_counts WHERE org = $1`, org).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if rows != want || n != want {
			t.Errorf("%s: %d rows, count %d, want %d", org, rows, n, want)
		}
	}
	// Nothing more to delete; a count that was already too low stays at 0.
	if _, err := db.pool.Exec(ctx, `UPDATE connection_log_counts SET n = 1 WHERE org = 'quiet'`); err != nil {
		t.Fatal(err)
	}
	if gone, err := db.DeleteOldConnectionLog(ctx, now.Add(24*time.Hour)); err != nil || gone != 5 {
		t.Fatalf("a day later: deleted %d, %v", gone, err)
	}
	var n int64
	if err := db.pool.QueryRow(ctx, `SELECT n FROM connection_log_counts WHERE org = 'quiet'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("count after: %d, %v", n, err)
	}
}

// Adds and prunes for one organization at once take its count row in the
// same order, so none deadlocks and no add is lost.
func TestConnectionLogAddAndPruneTogether(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)
	old := now.Add(-ConnectionLogKeep - time.Hour)
	const rounds = 8
	if _, err := db.pool.Exec(ctx, `INSERT INTO connection_log (org, connection_id, integration, at, caller, method, write, outcome)
		SELECT 'acme', 'c-1', 'fake', $2, 'page', 'GET', false, 'ok' FROM generate_series(1, $1)`, rounds*connectionLogPrune, old); err != nil {
		t.Fatal(err)
	}
	if _, err := db.pool.Exec(ctx, `INSERT INTO connection_log_counts (org, n) VALUES ('acme', $1)`, rounds*connectionLogPrune); err != nil {
		t.Fatal(err)
	}
	errs := make(chan error, 2*rounds)
	for i := 0; i < rounds; i++ {
		go func() {
			errs <- db.AddConnectionUse(ctx, ConnectionUse{Org: "acme", ConnectionID: "c-new", Integration: "fake", At: now, Caller: "page", Method: "GET", Outcome: "ok"})
		}()
		go func() {
			_, err := db.DeleteOldConnectionLog(ctx, now)
			errs <- err
		}()
	}
	for i := 0; i < 2*rounds; i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	var kept, n int64
	if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM connection_log WHERE connection_id = 'c-new'`).Scan(&kept); err != nil {
		t.Fatal(err)
	}
	if kept != rounds {
		t.Fatalf("kept %d new rows, want %d", kept, rounds)
	}
	if err := db.pool.QueryRow(ctx, `SELECT n FROM connection_log_counts WHERE org = 'acme'`).Scan(&n); err != nil || n != rounds {
		t.Fatalf("count %d, %v", n, err)
	}
}
