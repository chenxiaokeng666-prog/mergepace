package store

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

// EndedMergeTrain is a train that ended: how long it ran, why it ended
// and how many pull requests it held. A train that ended "landed" merged
// every one of them (web.trainEnd, #5872).
type EndedMergeTrain struct {
	Number  int
	Why     string
	Pulls   int
	Started time.Time
	Ended   time.Time
}

// MergeTrainLanded is the ended why of a train whose pull requests all
// merged.
const MergeTrainLanded = "landed"

// EndedMergeTrains is repo's trains that ended since since, newest first
// (the newest MaxEndedMergeTrains are kept), for Report's CI runs saved
// and the train's CI minutes.
func (db *DB) EndedMergeTrains(ctx context.Context, repo string, since time.Time) ([]EndedMergeTrain, error) {
	rows, err := db.pool.Query(ctx, `SELECT number, ended_why, pulls, started_at, ended_at FROM merge_trains
		WHERE repo = $1 AND ended_at IS NOT NULL AND ended_at >= $2 ORDER BY ended_at DESC, number DESC LIMIT $3`,
		strings.ToLower(repo), since.UTC(), MaxEndedMergeTrains)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EndedMergeTrain
	for rows.Next() {
		var t EndedMergeTrain
		var pulls []byte
		if err := rows.Scan(&t.Number, &t.Why, &pulls, &t.Started, &t.Ended); err != nil {
			return nil, err
		}
		var ps []MergeTrainPull
		if err := json.Unmarshal(pulls, &ps); err != nil {
			return nil, err
		}
		t.Pulls = len(ps)
		t.Started, t.Ended = t.Started.UTC(), t.Ended.UTC()
		out = append(out, t)
	}
	return out, rows.Err()
}
