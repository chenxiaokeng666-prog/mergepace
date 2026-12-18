package store

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mergepace/mergepace/internal/events"
)

// WhyMaxEvents is the most events a "why" page reads for one pull request
// or task: the newest ones.
const WhyMaxEvents = 500

// WhyKeep is how long the events behind a "why" page are kept (trust
// design, section 6).
const WhyKeep = 400 * 24 * time.Hour

// whyEventsSQL reads the newest events of one repository ($1) at or after
// $2 that a filter picks, newest first. The pull request filter also picks
// the pr_reverts events that name the pull request in their detail ($4), as
// why.ForPR does. Their column list is StatsEvents' (scanStatsEvent).
const whyEventsSQL = `SELECT id, at, repo, kind, agent, task, pr, detail FROM events
		WHERE lower(repo) = lower($1) AND at >= $2 AND (%s)
		ORDER BY at DESC, id DESC LIMIT %d`

// WhyEventsForPR reads repo's newest WhyMaxEvents events about pull request
// pr from the last WhyKeep before now, oldest first.
func (db *DB) WhyEventsForPR(ctx context.Context, repo string, pr int, now time.Time) ([]events.Event, error) {
	return db.whyEvents(ctx, `pr = $3 OR (kind = '`+events.PRReverts+`' AND detail = $4)`, repo, now, pr, strconv.Itoa(pr))
}

// WhyEventsForTask reads repo's newest WhyMaxEvents events about task from
// the last WhyKeep before now, oldest first.
func (db *DB) WhyEventsForTask(ctx context.Context, repo, task string, now time.Time) ([]events.Event, error) {
	return db.whyEvents(ctx, `task = $3`, repo, now, task)
}

func (db *DB) whyEvents(ctx context.Context, filter, repo string, now time.Time, args ...any) ([]events.Event, error) {
	rows, err := db.pool.Query(ctx, fmt.Sprintf(whyEventsSQL, filter, WhyMaxEvents),
		append([]any{strings.TrimSpace(repo), now.Add(-WhyKeep).UTC()}, args...)...)
	if err != nil {
		return nil, err
	}
	got, err := pgx.CollectRows(rows, scanStatsEvent)
	if err != nil {
		return nil, err
	}
	out := make([]events.Event, 0, len(got))
	for _, e := range got {
		out = append(out, e.Event)
	}
	slices.Reverse(out)
	return out, nil
}
