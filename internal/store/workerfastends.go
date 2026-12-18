package store

import (
	"context"
	"time"
)

// maxFastEndKeys caps FastEndedWorkerKeys.
const maxFastEndKeys = 10000

// FastEndedWorkerKeys returns the worker keys (their nonces: the holder of
// a start) whose last two confirmed starts since since both ended with the
// usage end "ended_fast" (the agent stopped within two minutes with its
// claim held, #6509), each with the time of the newer such report. A key
// whose newest start has no such report (a start still running, a test, a
// run that ended any other way) isn't returned, so the hold lifts by
// itself once the agent works again. At most maxFastEndKeys.
func (db *DB) FastEndedWorkerKeys(ctx context.Context, since time.Time) (map[string]time.Time, error) {
	rows, err := db.pool.Query(ctx, `SELECT holder, max(fast_at) FROM (
			SELECT s.holder,
				(SELECT max(u.received_at) FROM usage_reports u
					WHERE lower(u.repo) = lower(s.repo) AND u.start_id = s.id AND u.kind = 'final'
					AND u.end_reason = 'ended_fast' AND u.ignored_at IS NULL) AS fast_at,
				row_number() OVER (PARTITION BY s.holder ORDER BY s.state_at DESC, s.id DESC) AS k
			FROM launcher_starts s
			WHERE s.state = 'sent' AND s.holder <> '' AND s.state_at >= $1) t
		WHERE k <= 2
		GROUP BY holder
		HAVING count(*) = 2 AND bool_and(fast_at IS NOT NULL)
		LIMIT $2`, since.UTC(), maxFastEndKeys)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]time.Time{}
	for rows.Next() {
		var key string
		var at time.Time
		if err := rows.Scan(&key, &at); err != nil {
			return nil, err
		}
		out[key] = at
	}
	return out, rows.Err()
}
