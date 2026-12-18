package store

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// Each review counts once per pattern, in the repository's name in lower
// case; only reviews since the time asked count, and only patterns in at
// least min pull requests are listed, the most first (#868, #2783).
func TestRepeatedFindings(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	add := func(repo string, pr int, review string, at time.Time, patterns ...string) int {
		t.Helper()
		n, err := db.AddReviewFindings(ctx, repo, pr, review, patterns, at, now)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := add("Acme/App", 1, "r1", now.Add(-48*time.Hour), "internal/web/*.go", "internal/web/*.go", "docs/*.md", " ", "a\x00b"); n != 2 {
		t.Fatalf("added %d, want 2 (one per pattern, blanks and NUL left out)", n)
	}
	if n := add("acme/app", 1, "r1", now.Add(-48*time.Hour), "internal/web/*.go"); n != 0 {
		t.Fatalf("the same review again added %d", n)
	}
	add("acme/app", 2, "r2", now.Add(-24*time.Hour), "internal/web/*.go")
	add("acme/app", 3, "r3", now.Add(-time.Hour), "internal/web/*.go", "docs/*.md")
	add("acme/other", 9, "r1", now.Add(-time.Hour), "internal/web/*.go")
	// Older than the window: not kept at all.
	if n := add("acme/app", 4, "r4", now.Add(-FindingsKeep-time.Minute), "internal/web/*.go"); n != 0 {
		t.Fatalf("a review older than %v was kept", FindingsKeep)
	}
	if n := add("acme/app", 4, "", now, "x/*.go"); n != 0 {
		t.Fatal("a review without a key was kept")
	}

	got, err := db.RepeatedFindings(ctx, "ACME/app", now.Add(-FindingsKeep), time.Time{}, 3, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Pattern != "internal/web/*.go" || got[0].Reviews != 3 || fmt.Sprint(got[0].PRs) != "[3 2 1]" || !got[0].Last.Equal(now.Add(-time.Hour)) {
		t.Fatalf("repeated = %+v", got)
	}
	got, err = db.RepeatedFindings(ctx, "acme/app", now.Add(-FindingsKeep), time.Time{}, 2, 10)
	if err != nil || len(got) != 2 || got[1].Pattern != "docs/*.md" || got[1].Reviews != 2 {
		t.Fatalf("min 2: %+v, %v", got, err)
	}
	// A shorter window leaves the older reviews out.
	got, err = db.RepeatedFindings(ctx, "acme/app", now.Add(-30*time.Hour), time.Time{}, 3, 10)
	if err != nil || len(got) != 0 {
		t.Fatalf("since 30 h: %+v, %v", got, err)
	}
	// Only patterns with a row saved after newer: all were saved now, so a
	// minute ago keeps both and now keeps neither, though the reviews were
	// written an hour or more before.
	got, err = db.RepeatedFindings(ctx, "acme/app", now.Add(-FindingsKeep), now.Add(-time.Minute), 2, 10)
	if err != nil || len(got) != 2 || !got[0].Saved.Equal(now) {
		t.Fatalf("newer a minute ago: %+v, %v", got, err)
	}
	got, err = db.RepeatedFindings(ctx, "acme/app", now.Add(-FindingsKeep), now, 2, 10)
	if err != nil || len(got) != 0 {
		t.Fatalf("newer than the newest saved row: %+v, %v", got, err)
	}
	if got, err := db.RepeatedFindings(ctx, "acme/app", now.Add(-FindingsKeep), time.Time{}, 1, 0); err != nil || got != nil {
		t.Fatalf("limit 0: %+v, %v", got, err)
	}
}

// Rows past FindingsKeep go when rows are added, and a repository keeps at
// most FindingsMax rows, the newest.
func TestReviewFindingsBounded(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	if _, err := db.AddReviewFindings(ctx, "acme/old", 1, "r-old", []string{"a/*.go"}, t0, t0); err != nil {
		t.Fatal(err)
	}
	later := t0.Add(FindingsKeep + time.Hour)
	if _, err := db.AddReviewFindings(ctx, "acme/new", 1, "r-new", []string{"a/*.go"}, later, later); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM review_findings WHERE repo = 'acme/old'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("old rows left: %d, %v", n, err)
	}

	// Fill one repository past its cap: the oldest go.
	patterns := make([]string, FindingPatternsMax+5)
	for i := range patterns {
		patterns[i] = fmt.Sprintf("p%d/*.go", i)
	}
	reviews := FindingsMax/FindingPatternsMax + 1
	for i := range reviews {
		at := later.Add(time.Duration(i) * time.Minute)
		added, err := db.AddReviewFindings(ctx, "acme/full", i, fmt.Sprintf("r%04d", i), patterns, at, at)
		if err != nil {
			t.Fatal(err)
		}
		if added != FindingPatternsMax {
			t.Fatalf("review %d added %d, want at most %d", i, added, FindingPatternsMax)
		}
	}
	if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM review_findings WHERE repo = 'acme/full'`).Scan(&n); err != nil || n != FindingsMax {
		t.Fatalf("kept %d rows, want %d (%v)", n, FindingsMax, err)
	}
	var oldest int
	if err := db.pool.QueryRow(ctx, `SELECT min(pr) FROM review_findings WHERE repo = 'acme/full'`).Scan(&oldest); err != nil || oldest != 1 {
		t.Fatalf("oldest review kept is %d, want 1 (%v)", oldest, err)
	}
}

// A pattern counts once per pull request: three rounds of reviews (two
// reviewers each) on one pull request give 1, three pull requests give 3
// (#2783).
func TestRepeatedFindingsCountPullRequests(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	for i := range 6 {
		at := now.Add(time.Duration(i-10) * time.Minute)
		if _, err := db.AddReviewFindings(ctx, "acme/app", 7, fmt.Sprintf("r%d", i), []string{"internal/web/*.go"}, at, now); err != nil {
			t.Fatal(err)
		}
	}
	got, err := db.RepeatedFindings(ctx, "acme/app", now.Add(-FindingsKeep), time.Time{}, 1, 10)
	if err != nil || len(got) != 1 || got[0].Reviews != 1 || fmt.Sprint(got[0].PRs) != "[7]" {
		t.Fatalf("six reviews on one pull request: %+v, %v", got, err)
	}
	if got, err := db.RepeatedFindings(ctx, "acme/app", now.Add(-FindingsKeep), time.Time{}, 3, 10); err != nil || len(got) != 0 {
		t.Fatalf("one pull request reached 3: %+v, %v", got, err)
	}
	for _, pr := range []int{8, 9} {
		if _, err := db.AddReviewFindings(ctx, "acme/app", pr, fmt.Sprintf("p%d", pr), []string{"internal/web/*.go"}, now.Add(time.Duration(pr-10)*time.Second), now); err != nil {
			t.Fatal(err)
		}
	}
	got, err = db.RepeatedFindings(ctx, "acme/app", now.Add(-FindingsKeep), time.Time{}, 3, 10)
	if err != nil || len(got) != 1 || got[0].Reviews != 3 || fmt.Sprint(got[0].PRs) != "[9 8 7]" {
		t.Fatalf("three pull requests: %+v, %v", got, err)
	}
}

// A pattern goes to a planner start when a row was saved after the newest
// one an earlier start received, by when it was saved, not written: a
// review written before a start called in but saved after it reaches the
// next start. Only starts that called in and got them count; a start
// asked again gets them again, and one made earlier than the start that
// received them isn't held back by it (#2783).
func TestGiveRepeatedFindings(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	since := t0.Add(-FindingsKeep)
	add := func(pr int, review string, at, saved time.Time) {
		t.Helper()
		if _, err := db.AddReviewFindings(ctx, "acme/app", pr, review, []string{"internal/web/*.go"}, at, saved); err != nil {
			t.Fatal(err)
		}
	}
	give := func(id string, at time.Time) int {
		t.Helper()
		got, err := db.GiveRepeatedFindings(ctx, "Acme/App", id, at, since, 3, 5)
		if err != nil {
			t.Fatal(err)
		}
		return len(got)
	}
	add(1, "r1", t0.Add(-3*time.Hour), t0.Add(-3*time.Hour))
	add(2, "r2", t0.Add(-2*time.Hour), t0.Add(-2*time.Hour))
	add(3, "r3", t0.Add(-time.Hour), t0.Add(-time.Hour))

	if n := give("s-1", t0); n != 1 {
		t.Fatalf("first start got %d patterns, want 1", n)
	}
	if n := give("s-1", t0); n != 1 {
		t.Fatal("the start that received them lost them when asked again")
	}
	if n := give("s-2", t0.Add(time.Hour)); n != 0 {
		t.Fatal("the next start got them again with nothing new saved")
	}
	// A start made before s-1 isn't held back by s-1's.
	if n := give("s-0", t0.Add(-time.Minute)); n != 1 {
		t.Fatal("a start made before the one that received them got none")
	}
	// A review written before s-2 called in, saved after: the next start
	// gets it, and s-2 (which received nothing) doesn't count as given.
	add(4, "r4", t0.Add(30*time.Minute), t0.Add(2*time.Hour))
	if n := give("s-3", t0.Add(3*time.Hour)); n != 1 {
		t.Fatal("a review saved after the previous start called in wasn't given")
	}
	if n := give("s-4", t0.Add(4*time.Hour)); n != 0 {
		t.Fatal("given again after s-3 received it")
	}
	// The plain count is unchanged by what was given.
	if got, err := db.RepeatedFindings(ctx, "acme/app", since, time.Time{}, 3, 5); err != nil || len(got) != 1 || got[0].Reviews != 4 {
		t.Fatalf("count: %+v, %v", got, err)
	}
	if got, err := db.GiveRepeatedFindings(ctx, "acme/app", "", t0, since, 3, 5); err != nil || got != nil {
		t.Fatalf("a start without an ID: %+v, %v", got, err)
	}
}

// The clean-up of a repository's old rows waits for its lock, as the
// insert and the trim do, so they never deadlock (#2783).
func TestCleanFindingsTakesLock(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	if _, err := db.AddReviewFindings(ctx, "acme/old", 1, "r-old", []string{"a/*.go"}, t0, t0); err != nil {
		t.Fatal(err)
	}
	if _, err := db.GiveRepeatedFindings(ctx, "acme/old", "s-1", t0, t0.Add(-time.Hour), 1, 5); err != nil {
		t.Fatal(err)
	}
	later := t0.Add(FindingsKeep + time.Hour)

	hold, err := db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = hold.Rollback(ctx) }()
	if err := findingsLock(ctx, hold, "acme/old"); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		db.cleanReviewFindings(ctx, "acme/new", later)
	}()
	// Wait until the clean-up waits for the lock.
	for waiting := false; !waiting; {
		if err := db.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE locktype = 'advisory' AND NOT granted
			AND database = (SELECT oid FROM pg_database WHERE datname = current_database()))`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		select {
		case <-done:
			t.Fatal("the clean-up ran without the repository's lock")
		default:
		}
	}
	count := func(table string) int {
		var n int
		if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM `+table+` WHERE repo = 'acme/old'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if count("review_findings") != 1 {
		t.Fatal("old rows deleted while the lock was held")
	}
	if err := hold.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	<-done
	if n, g := count("review_findings"), count("review_findings_given"); n != 0 || g != 0 {
		t.Fatalf("after the lock: %d rows and %d given rows left", n, g)
	}
}
