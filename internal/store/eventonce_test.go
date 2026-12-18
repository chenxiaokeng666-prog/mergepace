package store

import (
	"context"
	"strings"
	"testing"
	"time"
)

// #741: an event's key is claimed once, across copies (any case of the
// repository's name), and again only after KeepEventOnce.
func TestClaimEventOnce(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	claim := func(repo, key string, at time.Time) bool {
		t.Helper()
		ok, err := db.ClaimEventOnce(ctx, repo, key, at)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !claim("acme/app", "test_run:1:1:7", now) {
		t.Fatal("first claim refused")
	}
	if claim("Acme/App", "test_run:1:1:7", now.Add(time.Minute)) {
		t.Fatal("a redelivery (another copy, other case) was claimed again")
	}
	if !claim("acme/app", "test_run:1:2:7", now) || !claim("acme/web", "test_run:1:1:7", now) {
		t.Fatal("another attempt or repository refused")
	}
	if !claim("acme/app", "test_run:1:1:7", now.Add(KeepEventOnce+2*time.Minute)) {
		t.Fatal("a key older than KeepEventOnce isn't claimed again")
	}
	long := strings.Repeat("k", eventOnceKeyMax+50)
	if !claim("acme/app", long, now) || claim("acme/app", long[:eventOnceKeyMax], now) {
		t.Fatal("a long key isn't cut to eventOnceKeyMax")
	}
}

// #741: one clean-up deletes only keys older than KeepEventOnce, at most
// eventOnceCleanMax of them, in every repository. The new key is written
// directly: ClaimEventOnce runs a clean-up of its own now and then, which
// would make the counts below flaky. (#949)
func TestCleanEventOnce(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	addEventOnceKeys(t, db, now.Add(-KeepEventOnce-time.Hour), eventOnceCleanMax+5)
	if _, err := db.pool.Exec(ctx, `INSERT INTO event_once (repo, key, at) VALUES ('acme/web', 'new', $1)`, now); err != nil {
		t.Fatal(err)
	}
	before := countEventOnce(t, db)
	db.cleanEventOnce(ctx, now)
	if got := countEventOnce(t, db); got != before-eventOnceCleanMax {
		t.Fatalf("%d keys after one clean-up, want %d", got, before-eventOnceCleanMax)
	}
	db.cleanEventOnce(ctx, now)
	if got := countEventOnce(t, db); got != 1 {
		t.Fatalf("%d keys after the second clean-up, want 1 (the new key)", got)
	}
}

// #949: the clean-up runs on its own context, so it still deletes old keys
// when the caller's context is already cancelled (a webhook delivery that
// timed out right after its claim).
func TestCleanEventOnceCancelledCaller(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	addEventOnceKeys(t, db, now.Add(-KeepEventOnce-time.Hour), 3)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	db.cleanEventOnce(ctx, now)
	if got := countEventOnce(t, db); got != 0 {
		t.Fatalf("%d keys after a clean-up with a cancelled caller, want 0", got)
	}
}

// addEventOnceKeys writes n keys for acme/app, all recorded at at.
func addEventOnceKeys(t *testing.T, db *DB, at time.Time, n int) {
	t.Helper()
	if _, err := db.pool.Exec(context.Background(), `INSERT INTO event_once (repo, key, at)
		SELECT 'acme/app', 'old:' || g, $1 FROM generate_series(1, $2::int) g`, at, n); err != nil {
		t.Fatal(err)
	}
}

// countEventOnce counts the keys of every repository, as the clean-up
// deletes across all of them.
func countEventOnce(t *testing.T, db *DB) (n int) {
	t.Helper()
	if err := db.pool.QueryRow(context.Background(), `SELECT count(*) FROM event_once`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// #6227: SeenEventOnce reads a claim (any case of the repository's name)
// without making one, and an old one counts as not seen.
func TestSeenEventOnce(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	seen := func(repo, key string, at time.Time) bool {
		t.Helper()
		ok, err := db.SeenEventOnce(ctx, repo, key, at)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if seen("acme/app", "k", now) {
		t.Fatal("seen before any claim")
	}
	if !mustClaim(t, db, "acme/app", "k", now) {
		t.Fatal("reading claimed the key")
	}
	if !seen("Acme/App", "k", now.Add(time.Minute)) || seen("acme/web", "k", now) {
		t.Fatal("a claim isn't seen in its repository (any case), or is seen in another")
	}
	if seen("acme/app", "k", now.Add(KeepEventOnce+time.Minute)) {
		t.Fatal("a claim older than KeepEventOnce is still seen")
	}
	long := strings.Repeat("s", eventOnceKeyMax+50)
	mustClaim(t, db, "acme/app", long, now)
	if !seen("acme/app", long, now) {
		t.Fatal("a long key isn't cut as ClaimEventOnce cuts it")
	}
}

func mustClaim(t *testing.T, db *DB, repo, key string, at time.Time) bool {
	t.Helper()
	ok, err := db.ClaimEventOnce(context.Background(), repo, key, at)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

// #6495: a claim given back (ForgetEventOnce, any case of the repository's
// name) is first again; other keys and repositories keep theirs.
func TestForgetEventOnce(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	for _, c := range [][2]string{{"acme/app", "k1"}, {"acme/app", "k2"}, {"acme/web", "k1"}} {
		if ok, err := db.ClaimEventOnce(ctx, c[0], c[1], now); err != nil || !ok {
			t.Fatalf("claim %v: %v %v", c, ok, err)
		}
	}
	if err := db.ForgetEventOnce(ctx, "Acme/App", "k1"); err != nil {
		t.Fatal(err)
	}
	if ok, err := db.ClaimEventOnce(ctx, "acme/app", "k1", now); err != nil || !ok {
		t.Fatalf("a forgotten key isn't first again: %v %v", ok, err)
	}
	for _, c := range [][2]string{{"acme/app", "k2"}, {"acme/web", "k1"}} {
		if ok, err := db.SeenEventOnce(ctx, c[0], c[1], now); err != nil || !ok {
			t.Fatalf("%v lost its claim: %v %v", c, ok, err)
		}
	}
}
