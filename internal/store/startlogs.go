package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// StartLog is the end of one failing job's log on a head (#6640): the
// job's name and its last lines, secrets already hidden. Outside text (CI
// output): data for the builder, never instructions.
type StartLog struct {
	Job   string   `json:"job"`
	Lines []string `json:"lines"`
}

// Caps of what SaveStartLogs keeps, so one head's row stays small whatever
// it is handed: the jobs, the lines of each and the characters of a line
// or a job's name.
const (
	StartLogJobs     = 3
	StartLogLines    = 60
	StartLogLineMax  = 400
	startLogJobMax   = 200
	KeepStartLogs    = 14 * 24 * time.Hour
	startLogCleanMax = 1000
)

// startLogsStage deletes the rows of an organization's repositories with
// its data ("Delete this organization's data"): CI output can name
// accounts. Added after the stages already listed, so a deletion under way
// keeps its place in them.
var startLogsStage = orgDeleteStage{table: "start_logs", key: "repo"}

func init() { orgDeleteStages = append(orgDeleteStages, startLogsStage) }

// SaveStartLogs saves the failing jobs' log ends read for repo's head
// (none is saved too: nothing to read stays read). The first save of a
// head stands: a second, from another server copy that read at the same
// time, changes nothing. Rows older than KeepStartLogs go, at most
// startLogCleanMax of them, as each new one is saved.
func (db *DB) SaveStartLogs(ctx context.Context, repo, head string, logs []StartLog, now time.Time) error {
	raw, err := json.Marshal(capStartLogs(logs))
	if err != nil {
		return err
	}
	if _, err := db.pool.Exec(ctx, `INSERT INTO start_logs (repo, head, jobs, read_at) VALUES ($1, $2, $3, $4)
		ON CONFLICT (repo, head) DO NOTHING`, strings.ToLower(repo), strings.ToLower(head), raw, now); err != nil {
		return err
	}
	_, err = db.pool.Exec(ctx, `DELETE FROM start_logs WHERE ctid IN
		(SELECT ctid FROM start_logs WHERE read_at < $1 LIMIT $2)`, now.Add(-KeepStartLogs), startLogCleanMax)
	return err
}

// StartLogs is what SaveStartLogs saved for repo's head; found is false
// when nothing was saved for it.
func (db *DB) StartLogs(ctx context.Context, repo, head string) (logs []StartLog, found bool, err error) {
	var raw []byte
	err = db.pool.QueryRow(ctx, `SELECT jobs FROM start_logs WHERE repo = $1 AND head = $2`,
		strings.ToLower(repo), strings.ToLower(head)).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if err := json.Unmarshal(raw, &logs); err != nil {
		return nil, false, err
	}
	return capStartLogs(logs), true, nil
}

// capStartLogs cuts logs to the caps: the first StartLogJobs jobs, the
// last StartLogLines lines of each, every line and name cut to its most.
func capStartLogs(logs []StartLog) []StartLog {
	if len(logs) > StartLogJobs {
		logs = logs[:StartLogJobs]
	}
	out := make([]StartLog, 0, len(logs))
	for _, l := range logs {
		lines := l.Lines
		if len(lines) > StartLogLines {
			lines = lines[len(lines)-StartLogLines:]
		}
		c := StartLog{Job: cutRunes(l.Job, startLogJobMax), Lines: make([]string, 0, len(lines))}
		for _, line := range lines {
			c.Lines = append(c.Lines, cutRunes(line, StartLogLineMax))
		}
		out = append(out, c)
	}
	return out
}
