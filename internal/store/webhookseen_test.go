package store

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// #1648, #1808: a delivery is claimed once across server copies (here, the
// same database) until KeepWebhookSeen has passed; a claim given back can
// be claimed again, and only the claim given back goes.
func TestClaimWebhookSeen(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC()
	claim := func(key string, at time.Time) bool {
		t.Helper()
		ok, err := db.ClaimWebhookSeen(ctx, key, at)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	forget := func(key string, at time.Time) {
		t.Helper()
		if err := db.ForgetWebhookSeen(ctx, key, at); err != nil {
			t.Fatal(err)
		}
	}
	done := func(key string, at time.Time) {
		t.Helper()
		if err := db.DoneWebhookSeen(ctx, key, at); err != nil {
			t.Fatal(err)
		}
	}
	key := strings.Repeat("ab", 32)
	if !claim(key, now) {
		t.Fatal("a delivery never handled can't be claimed")
	}
	if claim(key, now.Add(time.Minute)) {
		t.Fatal("a claimed delivery was claimed again")
	}
	if !claim(strings.Repeat("cd", 32), now) {
		t.Fatal("another delivery can't be claimed")
	}
	// Given back (handling failed): a redelivery claims it.
	forget(key, now)
	if !claim(key, now.Add(time.Minute)) {
		t.Fatal("a claim given back can't be claimed again")
	}
	// Giving back an older claim leaves the newer one.
	forget(key, now)
	if claim(key, now.Add(2*time.Minute)) {
		t.Fatal("giving back an older claim dropped the newer one")
	}
	// #1819: a claim never handled nor given back (its copy stopped) holds
	// for WebhookClaimFor, then a redelivery takes it over.
	if claim(key, now.Add(time.Minute+WebhookClaimFor-time.Second)) {
		t.Fatal("a fresh claim was taken over")
	}
	over := now.Add(time.Minute + WebhookClaimFor + time.Second)
	if !claim(key, over) {
		t.Fatal("a claim left by a stopped copy wasn't taken over after WebhookClaimFor")
	}
	// Handled: never taken over, and giving back its claim doesn't undo it.
	done(key, over)
	forget(key, over)
	if claim(key, over.Add(WebhookClaimFor+time.Hour)) {
		t.Fatal("a handled delivery was claimed again")
	}
	// Older than KeepWebhookSeen: claimed again.
	if !claim(key, over.Add(KeepWebhookSeen+time.Second)) {
		t.Fatal("a delivery handled longer ago than KeepWebhookSeen can't be claimed")
	}
	// A row written before claims were kept apart counts as handled.
	if _, err := db.pool.Exec(ctx, `INSERT INTO webhook_seen (key, at) VALUES ('before', $1)`, now); err != nil {
		t.Fatal(err)
	}
	if claim("before", now.Add(time.Hour)) {
		t.Fatal("a delivery remembered before #1819 was claimed again")
	}
	long := strings.Repeat("k", webhookSeenKeyMax+50)
	if !claim(long, now) {
		t.Fatal("a long key can't be claimed")
	}
	if claim(long[:webhookSeenKeyMax], now) {
		t.Fatal("a long key isn't cut to webhookSeenKeyMax")
	}
}

// #1808: of many copies claiming the same delivery at once, one wins.
func TestClaimWebhookSeenOnce(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Now()
	var wins atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ok, err := db.ClaimWebhookSeen(ctx, "same", now); err != nil {
				t.Error(err)
			} else if ok {
				wins.Add(1)
			}
		}()
	}
	wg.Wait()
	if n := wins.Load(); n != 1 {
		t.Fatalf("%d claims won, want 1", n)
	}
}

// #1819: a copy taking over a claim while the copy that held it marks the
// delivery handled never claims it: it waits, then finds the claim fresh.
func TestDoneWebhookSeenRacesTakeOver(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	start := time.Now().UTC()
	for i := range 20 {
		key := "race:" + strings.Repeat("x", i)
		if ok, err := db.ClaimWebhookSeen(ctx, key, start); err != nil || !ok {
			t.Fatalf("first claim: %v %v", ok, err)
		}
		later := start.Add(WebhookClaimFor + time.Minute)
		var wg sync.WaitGroup
		var took atomic.Bool
		wg.Add(2)
		go func() {
			defer wg.Done()
			if err := db.DoneWebhookSeen(ctx, key, later); err != nil {
				t.Error(err)
			}
		}()
		go func() {
			defer wg.Done()
			ok, err := db.ClaimWebhookSeen(ctx, key, later.Add(time.Millisecond))
			if err != nil {
				t.Error(err)
			}
			took.Store(ok)
		}()
		wg.Wait()
		// Taking over before the mark is fine (that copy acts); after it,
		// never. Either way, once marked, nothing claims it.
		if ok, err := db.ClaimWebhookSeen(ctx, key, later.Add(time.Hour)); err != nil || ok {
			t.Fatalf("claimed after it was handled: %v %v (took over during: %v)", ok, err, took.Load())
		}
	}
}

// #1648: one clean-up deletes only keys older than KeepWebhookSeen, at most
// webhookSeenCleanMax of them; the new key is written directly, as
// ClaimWebhookSeen runs a clean-up of its own now and then.
func TestCleanWebhookSeen(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	if _, err := db.pool.Exec(ctx, `INSERT INTO webhook_seen (key, at)
		SELECT 'old:' || g, $1 FROM generate_series(1, $2::int) g`, now.Add(-KeepWebhookSeen-time.Hour), webhookSeenCleanMax+5); err != nil {
		t.Fatal(err)
	}
	if _, err := db.pool.Exec(ctx, `INSERT INTO webhook_seen (key, at) VALUES ('new', $1)`, now); err != nil {
		t.Fatal(err)
	}
	count := func() (n int) {
		t.Helper()
		if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM webhook_seen`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := count()
	db.cleanWebhookSeen(ctx, now)
	if got := count(); got != before-webhookSeenCleanMax {
		t.Fatalf("%d keys after one clean-up, want %d", got, before-webhookSeenCleanMax)
	}
	// A cancelled caller (a delivery that timed out) still cleans up.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	db.cleanWebhookSeen(cctx, now)
	if got := count(); got != 1 {
		t.Fatalf("%d keys after the second clean-up, want 1 (the new key)", got)
	}
}
