package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// Closed prerequisites are kept per repository (any case) with when they
// were read, read by any copy after since, replaced on a newer read,
// deleted when forgotten, and the writer drops rows older than keep and
// past the cap (#3696).
func TestClosedIssues(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	// Near the database's clock: a reopen mark and its clean-up use it.
	t0 := time.Now().UTC().Truncate(time.Second)
	keep := 15 * time.Minute
	read := func(repo string, since time.Time, most int) map[int]time.Time {
		t.Helper()
		got, err := db.ClosedIssues(ctx, repo, since, most)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := read("acme/app", t0.Add(-keep), 10); len(got) != 0 {
		t.Fatalf("closed issues before any save: %v", got)
	}
	if err := db.SaveClosedIssue(ctx, "", 1, t0, keep, 10); err == nil {
		t.Fatal("saved a closed issue naming no repository")
	}
	if err := db.SaveClosedIssue(ctx, "acme/app", 0, t0, keep, 10); err == nil {
		t.Fatal("saved a closed issue without a number")
	}
	for i, n := range []int{31, 32} {
		if err := db.SaveClosedIssue(ctx, "Acme/App", n, t0.Add(time.Duration(i)*time.Minute), keep, 10); err != nil {
			t.Fatal(err)
		}
	}
	got := read("ACME/app", t0.Add(-keep), 10)
	if len(got) != 2 || !got[31].Equal(t0) || !got[32].Equal(t0.Add(time.Minute)) {
		t.Fatalf("read %v", got)
	}
	if got := read("acme/other", t0.Add(-keep), 10); len(got) != 0 {
		t.Fatalf("another repository's rows were read: %v", got)
	}
	// Only rows read after since count.
	if got := read("acme/app", t0, 10); len(got) != 1 || got[32].IsZero() {
		t.Fatalf("since not followed: %v", got)
	}
	// A newer read replaces the time.
	if err := db.SaveClosedIssue(ctx, "acme/app", 31, t0.Add(2*time.Minute), keep, 10); err != nil {
		t.Fatal(err)
	}
	if got := read("acme/app", t0.Add(-keep), 10); !got[31].Equal(t0.Add(2 * time.Minute)) {
		t.Fatalf("not replaced: %v", got)
	}
	// Reopened: gone for every copy.
	if err := db.ForgetClosedIssue(ctx, "ACME/APP", 31); err != nil {
		t.Fatal(err)
	}
	if got := read("acme/app", t0.Add(-keep), 10); len(got) != 1 || !got[31].IsZero() {
		t.Fatalf("forgotten row still read: %v", got)
	}
	// The writer deletes rows older than keep.
	later := t0.Add(keep + 2*time.Minute)
	if err := db.SaveClosedIssue(ctx, "acme/app", 40, later, keep, 10); err != nil {
		t.Fatal(err)
	}
	if got := read("acme/app", time.Time{}, 10); len(got) != 1 || got[40].IsZero() {
		t.Fatalf("old rows not deleted: %v", got)
	}
	// Past the cap the oldest go, and a read returns at most most rows.
	for i := 1; i <= 4; i++ {
		if err := db.SaveClosedIssue(ctx, "acme/app", 40+i, later.Add(time.Duration(i)*time.Second), keep, 3); err != nil {
			t.Fatal(err)
		}
	}
	got = read("acme/app", time.Time{}, 10)
	if len(got) != 3 || got[42].IsZero() || got[43].IsZero() || got[44].IsZero() {
		t.Fatalf("cap not kept, the newest 3 should stay: %v", got)
	}
	if got := read("acme/app", time.Time{}, 2); len(got) != 2 || got[43].IsZero() || got[44].IsZero() {
		t.Fatalf("read past most, or not the newest: %v", got)
	}
}

// A reopen leaves a mark (#3720): a save of a read made before it, by a
// copy that read the issue as closed just before the "reopened" event
// reached another copy, is refused and never brings the row back, with a
// row saved before or not; a read made after it (closed again) is kept.
func TestReopenedIssueIsNotSavedBackAsClosed(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	keep := 15 * time.Minute
	t0 := time.Now().UTC().Truncate(time.Second)
	closed := func() map[int]time.Time {
		t.Helper()
		got, err := db.ClosedIssues(ctx, "acme/app", t0.Add(-keep), 10)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	// #31 was saved before the reopen; #32 was read, not saved yet.
	if err := db.SaveClosedIssue(ctx, "acme/app", 31, t0.Add(-2*time.Second), keep, 10); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{31, 32} {
		if err := db.ForgetClosedIssue(ctx, "Acme/App", n); err != nil {
			t.Fatal(err)
		}
	}
	if got := closed(); len(got) != 0 {
		t.Fatalf("reopened issues still read as closed: %v", got)
	}
	// The late saves of reads made before the reopen.
	for _, n := range []int{31, 32} {
		err := db.SaveClosedIssue(ctx, "ACME/app", n, t0.Add(-time.Second), keep, 10)
		if !errors.Is(err, ErrIssueReopened) {
			t.Fatalf("late save of #%d = %v, want ErrIssueReopened", n, err)
		}
		var marked interface{ IssueReopened() bool }
		if !errors.As(err, &marked) || !marked.IssueReopened() {
			t.Fatalf("late save of #%d: %v can't be told apart outside the store", n, err)
		}
	}
	if got := closed(); len(got) != 0 {
		t.Fatalf("a late save brought a reopened issue back: %v", got)
	}
	// A read within reopenSkew of the reopen counts as before it.
	if err := db.SaveClosedIssue(ctx, "acme/app", 32, time.Now().UTC(), keep, 10); !errors.Is(err, ErrIssueReopened) {
		t.Fatalf("a read just after the reopen = %v, want ErrIssueReopened", err)
	}
	// Closed again: a read after the mark is kept; a read from before the
	// reopen arriving after it is still refused and leaves it as it is.
	again := time.Now().UTC().Add(time.Minute).Truncate(time.Microsecond)
	if err := db.SaveClosedIssue(ctx, "acme/app", 31, again, keep, 10); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveClosedIssue(ctx, "acme/app", 31, t0.Add(-time.Second), keep, 10); !errors.Is(err, ErrIssueReopened) {
		t.Fatalf("a read from before the reopen, after closed again = %v, want ErrIssueReopened", err)
	}
	if got := closed(); len(got) != 1 || !got[31].Equal(again) {
		t.Fatalf("closed again: read %v, want #31 at %v", got, again)
	}
	// Reopened again: the mark moves past the saved read.
	if err := db.ForgetClosedIssue(ctx, "acme/app", 31); err != nil {
		t.Fatal(err)
	}
	if got := closed(); len(got) != 0 {
		t.Fatalf("reopened twice, still read as closed: %v", got)
	}
	if err := db.SaveClosedIssue(ctx, "acme/app", 31, again, keep, 10); !errors.Is(err, ErrIssueReopened) {
		t.Fatalf("save of the read before the second reopen = %v, want ErrIssueReopened", err)
	}
	if err := db.ForgetClosedIssue(ctx, "", 31); err == nil {
		t.Fatal("marked a reopen naming no repository")
	}
}

// Marks are bounded with the rows: a save deletes them past keep and the
// cap, and a reopen alone (no saves) deletes them past reopenKeep and
// reopenMost (#3720).
func TestReopenMarksAreBounded(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	keep := 15 * time.Minute
	count := func(repo string) int {
		t.Helper()
		var n int
		if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM issue_states WHERE repo = $1`, repo).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, n := range []int{1, 2, 3} {
		if err := db.ForgetClosedIssue(ctx, "acme/app", n); err != nil {
			t.Fatal(err)
		}
	}
	if got := count("acme/app"); got != 3 {
		t.Fatalf("%d marks, want 3", got)
	}
	// A save past keep deletes them.
	later := time.Now().UTC().Add(keep + time.Minute)
	if err := db.SaveClosedIssue(ctx, "acme/app", 9, later, keep, 10); err != nil {
		t.Fatal(err)
	}
	if got := count("acme/app"); got != 1 {
		t.Fatalf("%d rows after a save past keep, want only the save", got)
	}
	// A save's cap counts marks, the newest kept.
	for _, n := range []int{1, 2} {
		if err := db.ForgetClosedIssue(ctx, "acme/b", n); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.SaveClosedIssue(ctx, "acme/b", 9, time.Now().UTC().Add(-time.Minute), keep, 2); err != nil {
		t.Fatal(err)
	}
	if got := count("acme/b"); got != 2 {
		t.Fatalf("%d rows past a cap of 2", got)
	}
	got, err := db.ClosedIssues(ctx, "acme/b", time.Time{}, 10)
	if err != nil || len(got) != 0 {
		t.Fatalf("the oldest (the save) should go first: %v, %v", got, err)
	}
	// A reopen alone deletes rows and marks older than reopenKeep.
	old := time.Now().UTC().Add(-reopenKeep - time.Minute)
	if _, err := db.pool.Exec(ctx, `INSERT INTO issue_states (repo, number, read_at, reopened_at) VALUES
		('acme/c', 1, $1, NULL), ('acme/c', 2, $1, $1)`, old); err != nil {
		t.Fatal(err)
	}
	if err := db.ForgetClosedIssue(ctx, "acme/c", 3); err != nil {
		t.Fatal(err)
	}
	if got := count("acme/c"); got != 1 {
		t.Fatalf("%d rows after a reopen, want only its mark", got)
	}
}
