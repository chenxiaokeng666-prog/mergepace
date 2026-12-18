package store

import (
	"context"
	"math/rand/v2"
	"time"
)

// KeepEventOnce is how long the key of an event recorded once is kept. A
// webhook redelivery comes within days; GitHub keeps deliveries for 3.
const KeepEventOnce = 7 * 24 * time.Hour

// eventOnceKeyMax caps a key's length, so an odd one can't grow the table.
const eventOnceKeyMax = 200

// ClaimEventOnce records that the event with key (in repo) is being
// recorded, and says whether this is the first time: false when this or
// another server copy already claimed it within KeepEventOnce. Keys older
// than that are deleted now and then, as claims are made. (#741)
func (db *DB) ClaimEventOnce(ctx context.Context, repo, key string, now time.Time) (bool, error) {
	if len(key) > eventOnceKeyMax {
		key = key[:eventOnceKeyMax]
	}
	tag, err := db.pool.Exec(ctx, `INSERT INTO event_once (repo, key, at) VALUES ($1, $2, $3)
		ON CONFLICT (lower(repo), key) DO UPDATE SET at = EXCLUDED.at WHERE event_once.at < $4`,
		repo, key, now, now.Add(-KeepEventOnce))
	if err != nil {
		return false, err
	}
	first := tag.RowsAffected() == 1
	// Spread the clean-up: about one claim in 100 deletes old keys, at most
	// eventOnceCleanMax of them, so one webhook delivery's work stays small.
	if rand.IntN(100) == 0 {
		db.cleanEventOnce(ctx, now)
	}
	return first, nil
}

// eventOnceCleanMax bounds the old keys one clean-up deletes.
const eventOnceCleanMax = 1000

// eventOnceCleanWait caps one clean-up's database call.
const eventOnceCleanWait = 2 * time.Second

// cleanEventOnce deletes up to eventOnceCleanMax keys older than
// KeepEventOnce. It runs on its own short context (keeping ctx's values, not
// its deadline), so a slow clean-up takes no time from the claim. A failure
// is ignored: the claim already stands, and the next clean-up tries again.
func (db *DB) cleanEventOnce(ctx context.Context, now time.Time) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), eventOnceCleanWait)
	defer cancel()
	_, _ = db.pool.Exec(ctx, `DELETE FROM event_once WHERE ctid IN
		(SELECT ctid FROM event_once WHERE at < $1 LIMIT $2)`, now.Add(-KeepEventOnce), eventOnceCleanMax)
}

// SeenEventOnce says whether the event with key (in repo) was claimed
// (ClaimEventOnce) within KeepEventOnce, by this or another server copy. It
// only reads: nothing is claimed.
func (db *DB) SeenEventOnce(ctx context.Context, repo, key string, now time.Time) (bool, error) {
	if len(key) > eventOnceKeyMax {
		key = key[:eventOnceKeyMax]
	}
	var seen bool
	err := db.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM event_once
		WHERE lower(repo) = lower($1) AND key = $2 AND at >= $3)`, repo, key, now.Add(-KeepEventOnce)).Scan(&seen)
	return seen, err
}

// ForgetEventOnce gives back the claim on key (in repo): the next
// ClaimEventOnce for it is first again. For work claimed before it was done
// that then failed (an email the mail server refused), so it is tried
// again rather than lost.
func (db *DB) ForgetEventOnce(ctx context.Context, repo, key string) error {
	if len(key) > eventOnceKeyMax {
		key = key[:eventOnceKeyMax]
	}
	_, err := db.pool.Exec(ctx, `DELETE FROM event_once WHERE lower(repo) = lower($1) AND key = $2`, repo, key)
	return err
}
