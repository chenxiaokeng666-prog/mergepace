package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// maxAgentCheckRows bounds the agent checks kept per repository
// (agent_checks): past it the oldest reports go first. A pull request
// whose reports went is then told to report its checks again.
const maxAgentCheckRows = 2000

// MaxAgentChecks is the most checks one report, and one head commit, may
// hold.
const MaxAgentChecks = 30

// AgentCheck is one check an agent ran on a pull request's head commit and
// reported (#154).
type AgentCheck struct {
	Name   string
	Passed bool
	// Skipped: the agent couldn't run the check where it works ("not run
	// here", #6096), so it is neither passed nor failed. Passed is false
	// then.
	Skipped  bool
	Duration time.Duration
	// Summary is a short line about the result, never a log.
	Summary string
	// Agent is who reported it, as the caller names agents.
	Agent string
	At    time.Time
	// NotRun is set when a person marked the check "not run here"
	// (#6308, MarkAgentCheckNotRun): Skipped is then true and Summary
	// is still the agent's own line.
	NotRun *NotRunMark
}

// NotRunMark is who marked an agent's check "not run here", when, why,
// and what the agent had reported (WasPassed: passed, else failed).
type NotRunMark struct {
	By        string
	At        time.Time
	Reason    string
	WasPassed bool
}

// ReportAgentChecks saves checks, reported by agent at at, for head, pull
// request pr's head commit in repo. A check reported again on the same
// commit replaces the earlier report; reports on the pull request's other
// commits are kept but never read for this head (a new push makes them
// stale), until the per-repository cap clears them. Every server copy,
// and the same one after a restart, reads them (AgentChecks). The caller
// checks that head is the pull request's head and who may report; this
// only stores.
func (db *DB) ReportAgentChecks(ctx context.Context, repo string, pr int, head, agent string, checks []AgentCheck, at time.Time) error {
	if repo == "" || pr <= 0 || head == "" || len(checks) == 0 {
		return errors.New("store: a report needs a repository, a pull request, its head and at least one check")
	}
	if len(checks) > MaxAgentChecks {
		return errors.New("store: too many checks in one report")
	}
	repo, head = strings.ToLower(repo), strings.ToLower(head)
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Other heads' reports are left alone: reads only return the asked
	// head's, so a push makes them stale anyway, and a report checked
	// against an older head that saves after one on a newer head must not
	// drop the newer head's. The per-repository cap below clears them out.
	for _, c := range checks {
		if _, err := tx.Exec(ctx, `INSERT INTO agent_checks (repo, pr, head, name, passed, skipped, duration_ms, summary, agent, reported_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
			ON CONFLICT (repo, pr, head, name) DO UPDATE SET passed = EXCLUDED.passed, skipped = EXCLUDED.skipped, duration_ms = EXCLUDED.duration_ms,
				summary = EXCLUDED.summary, agent = EXCLUDED.agent, reported_at = EXCLUDED.reported_at,
				marked_by = '', marked_at = NULL, mark_reason = '', was_passed = false`,
			repo, pr, head, c.Name, c.Passed && !c.Skipped, c.Skipped, c.Duration.Milliseconds(), c.Summary, agent, at.UTC()); err != nil {
			return err
		}
	}
	// One head keeps at most MaxAgentChecks names, the newest reports.
	if _, err := tx.Exec(ctx, `DELETE FROM agent_checks WHERE repo = $1 AND pr = $2 AND head = $3 AND name IN (
			SELECT name FROM agent_checks WHERE repo = $1 AND pr = $2 AND head = $3 ORDER BY reported_at DESC, name OFFSET $4)`,
		repo, pr, head, MaxAgentChecks); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM agent_checks WHERE (repo, pr, head, name) IN (
			SELECT repo, pr, head, name FROM agent_checks WHERE repo = $1 ORDER BY reported_at DESC, pr DESC, name OFFSET $2)`,
		repo, maxAgentCheckRows); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// AgentChecks returns the checks reported on head, pull request pr's head
// commit in repo, by name. Reports on any other commit aren't returned.
func (db *DB) AgentChecks(ctx context.Context, repo string, pr int, head string) ([]AgentCheck, error) {
	rows, err := db.pool.Query(ctx, `SELECT name, passed, skipped, duration_ms, summary, agent, reported_at,
		marked_by, marked_at, mark_reason, was_passed FROM agent_checks
		WHERE repo = $1 AND pr = $2 AND head = $3 ORDER BY name LIMIT $4`,
		strings.ToLower(repo), pr, strings.ToLower(head), MaxAgentChecks)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AgentCheck
	for rows.Next() {
		var c AgentCheck
		var ms int64
		var m NotRunMark
		var markedAt *time.Time
		if err := rows.Scan(&c.Name, &c.Passed, &c.Skipped, &ms, &c.Summary, &c.Agent, &c.At,
			&m.By, &markedAt, &m.Reason, &m.WasPassed); err != nil {
			return nil, err
		}
		if markedAt != nil {
			m.At = *markedAt
			c.NotRun = &m
		}
		c.Duration = time.Duration(ms) * time.Millisecond
		out = append(out, c)
	}
	return out, rows.Err()
}

// Why MarkAgentCheckNotRun changed nothing.
var (
	// ErrNoAgentCheck: no check by that name was reported on that head.
	ErrNoAgentCheck = errors.New("store: no such agent check on that head")
	// ErrAgentCheckSkipped: the check is already "not run here".
	ErrAgentCheckSkipped = errors.New("store: the agent check is already not run here")
)

// MarkAgentCheckNotRun turns check name, reported on head of pull request
// pr in repo, into "not run here" (skipped) for that head only, for a
// person (by) who gave reason, at at (#6308). It never makes a check
// passed. The row keeps what the agent reported (NotRunMark.WasPassed,
// and its summary) next to who, when and why. A check already skipped,
// or none by that name on head, changes nothing (ErrAgentCheckSkipped,
// ErrNoAgentCheck). The caller checks that head is the pull request's
// head and who may do it; this only stores. An agent reporting the check
// again on the same head replaces the mark (ReportAgentChecks); reports
// on other heads never carry it.
func (db *DB) MarkAgentCheckNotRun(ctx context.Context, repo string, pr int, head, name, by, reason string, at time.Time) error {
	if repo == "" || pr <= 0 || head == "" || name == "" || strings.TrimSpace(reason) == "" {
		return errors.New("store: marking a check needs a repository, a pull request, its head, the check and a reason")
	}
	repo, head = strings.ToLower(repo), strings.ToLower(head)
	tag, err := db.pool.Exec(ctx, `UPDATE agent_checks SET was_passed = passed, passed = false, skipped = true,
			marked_by = $5, marked_at = $6, mark_reason = $7
		WHERE repo = $1 AND pr = $2 AND head = $3 AND name = $4 AND NOT skipped`,
		repo, pr, head, name, by, at.UTC(), reason)
	if err != nil {
		return err
	}
	if tag.RowsAffected() > 0 {
		return nil
	}
	var skipped bool
	err = db.pool.QueryRow(ctx, `SELECT skipped FROM agent_checks WHERE repo = $1 AND pr = $2 AND head = $3 AND name = $4`,
		repo, pr, head, name).Scan(&skipped)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return ErrNoAgentCheck
	case err != nil:
		return err
	case skipped:
		return ErrAgentCheckSkipped
	}
	return ErrNoAgentCheck // gone between the two statements
}
