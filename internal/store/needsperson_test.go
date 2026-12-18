package store

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// An allow is kept per repository (any case) and task, read by every server
// copy (they share the database), and replaced when the task is allowed
// again with another Paths line (#2649).
func TestTaskAllows(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)
	read := func(repo string, tasks ...string) map[string]string {
		t.Helper()
		got, err := db.TaskAllows(ctx, repo, tasks)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := read("acme/app", "#1"); len(got) != 0 {
		t.Fatalf("nothing allowed yet: %v", got)
	}
	if err := db.AllowTask(ctx, "Acme/App", "#1", "k1", "octo", t0); err != nil {
		t.Fatal(err)
	}
	if got := read("acme/app", "#1", "#2"); len(got) != 1 || got["#1"] != "k1" {
		t.Fatalf("after the allow: %v", got)
	}
	// Another repository's tasks are its own.
	if got := read("acme/other", "#1"); len(got) != 0 {
		t.Fatalf("other repository: %v", got)
	}
	// Allowed again for a changed Paths line: the new key replaces the old.
	if err := db.AllowTask(ctx, "acme/app", "#1", "k2", "octo", t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := read("ACME/app", "#1"); got["#1"] != "k2" {
		t.Fatalf("allowed again: %v", got)
	}
	// No asks, no read; an allow without its parts is refused.
	if got := read("acme/app"); len(got) != 0 {
		t.Fatalf("no tasks asked: %v", got)
	}
	if err := db.AllowTask(ctx, "acme/app", "#3", "", "octo", t0); err == nil {
		t.Fatal("an allow without a paths key was saved")
	}
}

// At most maxTaskAllows allows are kept per repository: the oldest go
// first, and other repositories keep theirs.
func TestTaskAllowsCapped(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)
	if _, err := db.pool.Exec(ctx, `INSERT INTO task_allows (repo, task, paths_key, allowed_at)
		SELECT 'acme/app', '#' || n, 'k', $1::timestamptz + n * interval '1 second' FROM generate_series(1, $2::int) AS n`,
		t0, maxTaskAllows); err != nil {
		t.Fatal(err)
	}
	if err := db.AllowTask(ctx, "acme/other", "#1", "k", "octo", t0); err != nil {
		t.Fatal(err)
	}
	if err := db.AllowTask(ctx, "acme/app", "#new", "k", "octo", t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, err := db.TaskAllows(ctx, "acme/app", []string{"#1", "#2", "#new", fmt.Sprintf("#%d", maxTaskAllows)})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got["#1"]; ok || len(got) != 3 {
		t.Fatalf("after the cap: %v (want #1, the oldest, gone)", got)
	}
	var n int
	if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM task_allows WHERE repo = 'acme/app'`).Scan(&n); err != nil || n != maxTaskAllows {
		t.Fatalf("rows kept: %d, %v", n, err)
	}
	if other, err := db.TaskAllows(ctx, "acme/other", []string{"#1"}); err != nil || other["#1"] != "k" {
		t.Fatalf("other repository: %v, %v", other, err)
	}
}
