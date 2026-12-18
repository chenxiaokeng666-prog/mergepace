package store

import (
	"context"
	"testing"
	"time"
)

// #5307: a merge commit's auto-revert is taken once per repository, by
// any server copy (another DB handle on the same database), in any case
// of the commit; another repository or commit is its own.
func TestTakeAutoRevert(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC()
	take := func(d *DB, key, commit string) bool {
		t.Helper()
		ok, err := d.TakeAutoRevert(ctx, key, commit, 7, now)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !take(db, "github:101", "abc123def456") {
		t.Fatal("first take refused")
	}
	if take(db, "github:101", "ABC123DEF456") {
		t.Fatal("the same commit was taken twice")
	}
	if err := db.SetAutoRevert(ctx, "github:101", "abc123def456", 51); err != nil {
		t.Fatal(err)
	}
	if take(db, "github:101", "abc123def456") {
		t.Fatal("taken again once its revert was saved")
	}
	if !take(db, "github:102", "abc123def456") || !take(db, "github:101", "0123456789ab") {
		t.Fatal("another repository or commit refused")
	}
	if pr, revert, err := db.AutoRevertOf(ctx, "github:101", "ABC123DEF456"); err != nil || pr != 7 || revert != 51 {
		t.Fatalf("AutoRevertOf = #%d, revert #%d, %v; want #7, #51", pr, revert, err)
	}
	if pr, revert, err := db.AutoRevertOf(ctx, "github:102", "0000000000aa"); err != nil || pr != 0 || revert != 0 {
		t.Fatalf("AutoRevertOf a commit never taken = #%d, #%d, %v", pr, revert, err)
	}
	if _, _, err := db.AutoRevertOf(ctx, "", "abc"); err == nil {
		t.Error("AutoRevertOf without a repository answered")
	}
	var revert int
	if err := db.pool.QueryRow(ctx, `SELECT revert FROM auto_reverts WHERE repo_key = 'github:101' AND merge_commit = 'abc123def456'`).Scan(&revert); err != nil || revert != 51 {
		t.Fatalf("saved revert = %d, %v", revert, err)
	}
	for _, bad := range [][2]string{{"", "abc"}, {"github:101", " "}} {
		if _, err := db.TakeAutoRevert(ctx, bad[0], bad[1], 7, now); err == nil {
			t.Errorf("TakeAutoRevert(%q, %q) took it", bad[0], bad[1])
		}
	}
	if _, err := db.TakeAutoRevert(ctx, "github:101", "fff", 0, now); err == nil {
		t.Error("a take without a pull request was accepted")
	}
}
