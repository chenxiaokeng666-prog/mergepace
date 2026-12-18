package store

import (
	"context"
	"time"
)

// TaskSeenMax is the most task_seen times TaskSeenTimes answers with. A
// repository sees a handful of new tasks an hour, so a day holds far fewer;
// past it the newest are left out (the oldest kept), which only makes a
// later run count as empty: the strict side.
const TaskSeenMax = 5000

// TaskSeenTimes lists when tasks were first seen in repo's ready list
// (task_seen events, saved by the stats worker) from from up to to, oldest
// first, at most TaskSeenMax. It is how the dispatcher tells a planner run
// that wrote tasks from an empty one (a planner start counts toward
// planner_daily only when none was seen while it ran, #4700). The read uses
// the events_repo_at index and answers from saved rows, so a restart or
// another server copy tells the same.
func (db *DB) TaskSeenTimes(ctx context.Context, repo string, from, to time.Time) ([]time.Time, error) {
	rows, err := db.pool.Query(ctx, `SELECT at FROM events
		WHERE lower(repo) = lower($1) AND kind = 'task_seen' AND at >= $2 AND at <= $3
		ORDER BY at LIMIT $4`, repo, from.UTC(), to.UTC(), TaskSeenMax)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []time.Time
	for rows.Next() {
		var at time.Time
		if err := rows.Scan(&at); err != nil {
			return nil, err
		}
		out = append(out, at.UTC())
	}
	return out, rows.Err()
}
