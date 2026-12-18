package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"time"
)

// holdsCleaner tracks a DB's background clean-up of old holds: at most one
// runs at a time, none starts once the DB is closing, and Close waits for
// the one running (wg) before it closes the pool.
type holdsCleaner struct {
	mu      sync.Mutex
	running bool // a clean-up runs
	closed  bool // Close was called
	wg      sync.WaitGroup
}

// start reports whether a clean-up may start now, and if so marks it
// running; the caller then calls done when it ends.
func (h *holdsCleaner) start() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.running || h.closed {
		return false
	}
	h.running = true
	h.wg.Add(1)
	return true
}

func (h *holdsCleaner) done() {
	h.mu.Lock()
	h.running = false
	h.mu.Unlock()
	h.wg.Done()
}

// close stops new clean-ups and waits for the one running, if any.
func (h *holdsCleaner) close() {
	h.mu.Lock()
	h.closed = true
	h.mu.Unlock()
	h.wg.Wait()
}

const (
	// HoldForgetAfter: a hold no dispatcher run saw for this long starts
	// again when it is seen next (its repository wasn't run, so it didn't
	// hold in a row), and its row is deleted now and then.
	HoldForgetAfter = 24 * time.Hour
	// holdsMax bounds the reasons saved per repository and run.
	holdsMax = 100
	// holdsCleanMax bounds the old rows one clean-up deletes, and
	// holdsCleanWait its database call.
	holdsCleanMax  = 1000
	holdsCleanWait = 2 * time.Second
)

// KeepHolds saves the reasons work is held back in repo after a dispatcher
// run at now (#1457) and returns when each started: the saved start for a
// reason a run saw within HoldForgetAfter, else now. The repository's other
// reasons ended and are deleted; no reasons deletes them all. Any server
// copy, and the same one after a restart, so counts a hold from its first
// start. At most holdsMax reasons are saved (the first, sorted); the rest
// are left out of the answer.
func (db *DB) KeepHolds(ctx context.Context, repo string, reasons []string, now time.Time) (map[string]time.Time, error) {
	reasons = slices.Clone(reasons)
	slices.Sort(reasons)
	reasons = slices.Compact(reasons)
	if len(reasons) > holdsMax {
		reasons = reasons[:holdsMax]
	}
	keys := make([]string, len(reasons))
	byKey := make(map[string]string, len(reasons))
	for i, r := range reasons {
		sum := sha256.Sum256([]byte(r))
		keys[i] = hex.EncodeToString(sum[:])
		byKey[keys[i]] = r
	}
	now = now.UTC()
	rows, err := db.pool.Query(ctx, `WITH gone AS (
			DELETE FROM dispatch_holds WHERE repo = $1 AND NOT (reason = ANY($2::text[]))
		)
		INSERT INTO dispatch_holds (repo, reason, since, seen) SELECT $1, k, $3, $3 FROM unnest($2::text[]) AS k
		ON CONFLICT (repo, reason) DO UPDATE SET seen = EXCLUDED.seen,
			since = CASE WHEN dispatch_holds.seen < $4 THEN EXCLUDED.since ELSE dispatch_holds.since END
		RETURNING reason, since`, strings.ToLower(repo), keys, now, now.Add(-HoldForgetAfter))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]time.Time, len(keys))
	for rows.Next() {
		var key string
		var since time.Time
		if err := rows.Scan(&key, &since); err != nil {
			return nil, err
		}
		if r, ok := byKey[key]; ok {
			out[r] = since.UTC()
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Spread the clean-up of repositories no longer run: about one call in
	// 100, at most holdsCleanMax rows, in the background (so the caller,
	// which holds the repository's lock, never waits for it) and one at a
	// time.
	if rand.IntN(100) == 0 {
		db.cleanHoldsSoon(ctx, now)
	}
	return out, nil
}

// cleanHoldsSoon starts cleanHolds in the background unless one is running
// or the DB is closing.
func (db *DB) cleanHoldsSoon(ctx context.Context, now time.Time) {
	if !db.holdsClean.start() {
		return
	}
	go func() {
		defer db.holdsClean.done()
		db.cleanHolds(ctx, now)
	}()
}

// cleanHolds deletes up to holdsCleanMax rows no run saw within
// HoldForgetAfter, on its own short context; a failure is ignored (the next
// clean-up tries again, and KeepHolds starts such a hold again anyway).
func (db *DB) cleanHolds(ctx context.Context, now time.Time) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), holdsCleanWait)
	defer cancel()
	_, _ = db.pool.Exec(ctx, `DELETE FROM dispatch_holds WHERE ctid IN
		(SELECT ctid FROM dispatch_holds WHERE seen < $1 LIMIT $2)`, now.Add(-HoldForgetAfter), holdsCleanMax)
}
