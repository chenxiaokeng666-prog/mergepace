package store

import (
	"context"
	"time"
)

// The time a request is in flight, per server copy and UTC hour (#4917).
//
// Each copy keeps its hours in memory (internal/web, inflight.go) and
// writes them here as absolute numbers under its own copy ID (a new one at
// each start), so a second write never counts twice and a copy that
// stopped keeps its hours. The share over the last days adds every copy's
// rows up. Nothing here names a repository or a person: a copy ID, an hour
// and two durations.

// KeepInFlight is how long the hours are kept: the 7-day share and a day
// to spare.
const KeepInFlight = 8 * 24 * time.Hour

// inFlightCleanMax bounds the old rows one save deletes.
const inFlightCleanMax = 5000

// InFlightHour is one copy's time in one UTC hour.
type InFlightHour struct {
	// Hour is the UTC hour (on the hour).
	Hour time.Time
	// Busy is the time the copy had at least one request in flight.
	Busy time.Duration
	// Up is the time the copy was running.
	Up time.Duration
}

// SaveInFlight writes copy's hours at now, replacing what copy wrote
// before for the same hours, and deletes rows older than KeepInFlight (at
// most inFlightCleanMax a save) along with the days logged before then.
func (db *DB) SaveInFlight(ctx context.Context, copy string, hours []InFlightHour, now time.Time) error {
	if len(hours) > 0 {
		hs := make([]time.Time, len(hours))
		busy := make([]int64, len(hours))
		up := make([]int64, len(hours))
		for i, h := range hours {
			hs[i], busy[i], up[i] = h.Hour.UTC(), h.Busy.Milliseconds(), h.Up.Milliseconds()
		}
		if _, err := db.pool.Exec(ctx, `INSERT INTO inflight_hours (copy, hour, busy_ms, up_ms, saved)
			SELECT $1, h, b, u, $2
			FROM unnest($3::timestamptz[], $4::bigint[], $5::bigint[]) AS x(h, b, u)
			ON CONFLICT (copy, hour) DO UPDATE SET
				busy_ms = EXCLUDED.busy_ms, up_ms = EXCLUDED.up_ms, saved = EXCLUDED.saved`,
			copy, now, hs, busy, up); err != nil {
			return err
		}
	}
	old := now.Add(-KeepInFlight)
	if _, err := db.pool.Exec(ctx, `DELETE FROM inflight_hours WHERE ctid IN
		(SELECT ctid FROM inflight_hours WHERE hour < $1 LIMIT $2)`, old, inFlightCleanMax); err != nil {
		return err
	}
	_, err := db.pool.Exec(ctx, `DELETE FROM inflight_logged WHERE day < ($1::timestamptz AT TIME ZONE 'UTC')::date`, old)
	return err
}

// InFlightSince sums every copy's saved hours from since (rounded down to
// its hour) on: the time with a request in flight and the time up.
func (db *DB) InFlightSince(ctx context.Context, since time.Time) (busy, up time.Duration, err error) {
	var b, u int64
	err = db.pool.QueryRow(ctx, `SELECT coalesce(sum(busy_ms), 0)::bigint, coalesce(sum(up_ms), 0)::bigint
		FROM inflight_hours WHERE hour >= $1`, since.UTC().Truncate(time.Hour)).Scan(&b, &u)
	return time.Duration(b) * time.Millisecond, time.Duration(u) * time.Millisecond, err
}

// ClaimInFlightLog reports whether this call is the first to claim the UTC
// day of at for its daily in-flight line: true once a day, across copies
// and restarts.
func (db *DB) ClaimInFlightLog(ctx context.Context, at time.Time) (bool, error) {
	day := at.UTC().Truncate(24 * time.Hour)
	tag, err := db.pool.Exec(ctx, `INSERT INTO inflight_logged (day) VALUES (($1::timestamptz AT TIME ZONE 'UTC')::date) ON CONFLICT DO NOTHING`, day)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}
