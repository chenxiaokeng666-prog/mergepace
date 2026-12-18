package main

import (
	"context"
	"time"
)

// MarkAgentCheckNotRun marks a check an agent reported "not run here" for
// a person (#6308; web's agentCheckNotRunStore). Until the database is
// connected it fails and nothing changes.
func (a agentChecksDB) MarkAgentCheckNotRun(ctx context.Context, repo string, pr int, head, name, by, reason string, at time.Time) error {
	db := a.conn()
	if db == nil {
		return errNoDB
	}
	return db.MarkAgentCheckNotRun(ctx, repo, pr, head, name, by, reason, at)
}
