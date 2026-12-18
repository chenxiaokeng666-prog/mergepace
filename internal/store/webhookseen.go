package store

import (
	"context"
	"math/rand/v2"
	"time"
)

// KeepWebhookSeen is how long a handled webhook delivery is remembered.
// Deliveries older than 3 days don't act anyway (their payload's own time
// is checked), and GitHub keeps deliveries for 3 days.
const KeepWebhookSeen = 4 * 24 * time.Hour

// webhookSeenKeyMax caps a key's length (a SHA-256 in hex is 64), so an odd
// one can't grow the table.
const webhookSeenKeyMax = 128

// WebhookClaimFor is how long a claim on a delivery not yet handled holds
// (#1819): a server copy that stopped (restart, crash) after claiming a
// delivery and before giving the claim back or marking it handled would
// otherwise leave it reading as handled for KeepWebhookSeen. A delivery
// marked handled is never taken over.
const WebhookClaimFor = 5 * time.Minute

// webhookClaimPrefix starts a claim's key. A handled delivery keeps the
// plain key, so rows written before claims were kept apart (#1819) count
// as handled: nothing gets looser.
const webhookClaimPrefix = "claim:"

// ClaimWebhookSeen claims the delivery with key at now, before it is
// handled, so it acts on one server copy only (#1648, #1808). It returns
// true when this call claimed it, false when it was handled within
// KeepWebhookSeen before now, or this or another copy claimed it within
// WebhookClaimFor before now. An older claim, never marked handled, is
// taken over (#1819). Keys older than KeepWebhookSeen are deleted now and
// then, as keys are claimed.
//
// DoneWebhookSeen refreshes the claim in the same transaction as it marks
// the delivery handled, so a claim taken over at that moment waits for it
// and then finds the claim fresh.
func (db *DB) ClaimWebhookSeen(ctx context.Context, key string, now time.Time) (bool, error) {
	key, now = seenKey(key), now.Truncate(time.Microsecond)
	tag, err := db.pool.Exec(ctx, `INSERT INTO webhook_seen (key, at)
		SELECT $1, $3 WHERE NOT EXISTS (SELECT 1 FROM webhook_seen WHERE key = $2 AND at >= $4)
		ON CONFLICT (key) DO UPDATE SET at = EXCLUDED.at WHERE webhook_seen.at < $5`,
		webhookClaimPrefix+key, key, now, now.Add(-KeepWebhookSeen), now.Add(-WebhookClaimFor))
	if err != nil {
		return false, err
	}
	// Spread the clean-up: about one claim in 100 deletes old keys, at most
	// webhookSeenCleanMax of them, so one delivery's work stays small.
	if rand.IntN(100) == 0 {
		db.cleanWebhookSeen(ctx, now)
	}
	return tag.RowsAffected() == 1, nil
}

// DoneWebhookSeen marks the delivery with key handled at now, after
// ClaimWebhookSeen claimed it and handling it succeeded: from then on it
// is never claimed again within KeepWebhookSeen (#1819).
func (db *DB) DoneWebhookSeen(ctx context.Context, key string, now time.Time) error {
	key, now = seenKey(key), now.Truncate(time.Microsecond)
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // a no-op after Commit
	// The claim first: a copy taking it over waits for this transaction,
	// then sees the claim fresh and the delivery handled.
	if _, err := tx.Exec(ctx, `UPDATE webhook_seen SET at = GREATEST(at, $2) WHERE key = $1`, webhookClaimPrefix+key, now); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO webhook_seen (key, at) VALUES ($1, $2)
		ON CONFLICT (key) DO UPDATE SET at = EXCLUDED.at`, key, now); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ForgetWebhookSeen gives back the claim ClaimWebhookSeen made on key at
// now, when handling the delivery failed, so a redelivery acts. A newer
// claim on the same key, and a delivery marked handled, are left alone.
func (db *DB) ForgetWebhookSeen(ctx context.Context, key string, now time.Time) error {
	_, err := db.pool.Exec(ctx, `DELETE FROM webhook_seen WHERE key = $1 AND at = $2`, webhookClaimPrefix+seenKey(key), now.Truncate(time.Microsecond))
	return err
}

// seenKey cuts key to webhookSeenKeyMax.
func seenKey(key string) string {
	if len(key) > webhookSeenKeyMax {
		return key[:webhookSeenKeyMax]
	}
	return key
}

// webhookSeenCleanMax bounds the old keys one clean-up deletes.
const webhookSeenCleanMax = 1000

// webhookSeenCleanWait caps one clean-up's database call.
const webhookSeenCleanWait = 2 * time.Second

// cleanWebhookSeen deletes up to webhookSeenCleanMax keys older than
// KeepWebhookSeen, on its own short context (keeping ctx's values, not its
// deadline). A failure is ignored: the next clean-up tries again.
func (db *DB) cleanWebhookSeen(ctx context.Context, now time.Time) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), webhookSeenCleanWait)
	defer cancel()
	_, _ = db.pool.Exec(ctx, `DELETE FROM webhook_seen WHERE ctid IN
		(SELECT ctid FROM webhook_seen WHERE at < $1 LIMIT $2)`, now.Add(-KeepWebhookSeen), webhookSeenCleanMax)
}
