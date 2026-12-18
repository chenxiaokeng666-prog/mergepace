package store

import (
	"context"
	"reflect"
	"testing"
	"time"
)

// Saved merges (#6195): one row per merge however often it is seen, newest
// first, any letter case of the repository, at most MergedKeep each.
func TestMergedFiles(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)

	if has, err := db.HasMergedFiles(ctx, "acme/app", 7); err != nil || has {
		t.Fatalf("nothing saved yet: %v %v", has, err)
	}
	if err := db.SaveMergedFiles(ctx, "Acme/App", 7, t0, []string{"a.go", "a_test.go"}); err != nil {
		t.Fatal(err)
	}
	// Seen again (the webhook after Mergepace's own merge, another copy):
	// the first save stays, one row.
	if err := db.SaveMergedFiles(ctx, "acme/app", 7, t0.Add(time.Minute), []string{"other.go"}); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveMergedFiles(ctx, "acme/app", 8, t0.Add(time.Hour), nil); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveMergedFiles(ctx, "acme/other", 9, t0, []string{"x"}); err != nil {
		t.Fatal(err)
	}
	if has, err := db.HasMergedFiles(ctx, "ACME/app", 7); err != nil || !has {
		t.Fatalf("saved merge not found: %v %v", has, err)
	}
	got, err := db.MergedFiles(ctx, "acme/APP")
	if err != nil {
		t.Fatal(err)
	}
	want := []MergedPull{
		{Number: 8, MergedAt: t0.Add(time.Hour), Files: []string{}},
		{Number: 7, MergedAt: t0, Files: []string{"a.go", "a_test.go"}},
	}
	for i := range got {
		got[i].MergedAt = got[i].MergedAt.UTC()
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}

	for _, bad := range []struct {
		repo string
		pull int
		at   time.Time
	}{{"", 1, t0}, {"acme/app", 0, t0}, {"acme/app", 1, time.Time{}}} {
		if err := db.SaveMergedFiles(ctx, bad.repo, bad.pull, bad.at, nil); err == nil {
			t.Fatalf("saved %+v", bad)
		}
	}
	if err := db.SaveMergedFiles(ctx, "acme/app", 1, t0, make([]string, MaxMergedFiles+1)); err == nil {
		t.Fatal("saved more files than one merge can have")
	}
}

// Only the newest MergedKeep merges of a repository stay; a merge older
// than all of them, saved late, isn't kept; other repositories keep theirs.
func TestMergedFilesKeepsNewest(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	if err := db.SaveMergedFiles(ctx, "acme/other", 1, t0.Add(-time.Hour), []string{"x"}); err != nil {
		t.Fatal(err)
	}
	for n := 1; n <= MergedKeep+5; n++ {
		if err := db.SaveMergedFiles(ctx, "acme/app", n, t0.Add(time.Duration(n)*time.Minute), []string{"f"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.SaveMergedFiles(ctx, "acme/app", 1000, t0.Add(-time.Hour), []string{"old"}); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM merged_pull_files WHERE repo_key = 'acme/app'`).Scan(&n); err != nil || n != MergedKeep {
		t.Fatalf("%d rows kept (%v), want %d", n, err, MergedKeep)
	}
	got, err := db.MergedFiles(ctx, "acme/app")
	if err != nil || len(got) != MergedKeep || got[0].Number != MergedKeep+5 || got[len(got)-1].Number != 6 {
		t.Fatalf("got %d merges, first %d, last %d (%v); want %d, %d to 6", len(got), got[0].Number, got[len(got)-1].Number, err, MergedKeep, MergedKeep+5)
	}
	if other, err := db.MergedFiles(ctx, "acme/other"); err != nil || len(other) != 1 {
		t.Fatalf("another repository's merges: %+v %v", other, err)
	}
}

// A merge is kept only while fewer than MergedKeep saved merges are newer
// (a merge at the same time counts by its number).
func TestWouldKeepMerged(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	keep := func(pull int, at time.Time) bool {
		t.Helper()
		k, err := db.WouldKeepMerged(ctx, "acme/app", pull, at)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	for n := 1; n < MergedKeep; n++ {
		if err := db.SaveMergedFiles(ctx, "acme/app", n, t0.Add(time.Duration(n)*time.Minute), nil); err != nil {
			t.Fatal(err)
		}
	}
	if !keep(1000, t0.Add(-time.Hour)) {
		t.Fatal("with fewer than MergedKeep saved, every merge is kept")
	}
	if err := db.SaveMergedFiles(ctx, "acme/app", MergedKeep, t0.Add(time.Duration(MergedKeep)*time.Minute), nil); err != nil {
		t.Fatal(err)
	}
	// Full: the oldest kept is pull 1 at t0+1m.
	if keep(1000, t0.Add(-time.Hour)) {
		t.Fatal("a merge older than all 200 kept is not kept")
	}
	if keep(1, t0.Add(time.Minute)) {
		t.Fatal("the oldest kept merge itself is already saved: nothing to read")
	}
	if keep(0+1, t0) {
		t.Fatal("older than the oldest kept")
	}
	if !keep(5000, t0.Add(time.Hour)) {
		t.Fatal("a newer merge is kept")
	}
	if !keep(2000, t0.Add(time.Minute)) {
		t.Fatal("same time, higher number sorts newer: kept")
	}
	if k, err := db.WouldKeepMerged(ctx, "acme/other", 1, t0.Add(-time.Hour)); err != nil || !k {
		t.Fatalf("another repository has room: %v %v", k, err)
	}
}
