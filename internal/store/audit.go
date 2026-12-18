package store

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mergepace/mergepace/internal/events"
)

// The audit log read from the database (trust design, section 6, "Who did
// what, and why"; #5083): a repository's events of events.AuditKinds for
// AuditEventsKeep, a page at a time, past the newest events kept in memory.

// AuditEventsKeep is how long the audit log's events are kept, whatever
// retention.raw_days says (DeleteOldEvents), and how far back AuditEvents
// reads: as long as the audit table's entries (AuditKeep).
const AuditEventsKeep = AuditKeep

// AuditEventsMax is the most events one AuditEvents page returns.
const AuditEventsMax = 200

// AuditCursor is where a page of AuditEvents starts: opaque text for a page
// link, the time (Unix nanoseconds) and ID of the last event of the page
// before. "" is the newest.
type AuditCursor string

// auditCursor makes the cursor after the event at at with id.
func auditCursor(at time.Time, id int64) AuditCursor {
	return AuditCursor(strconv.FormatInt(at.UnixNano(), 10) + "-" + strconv.FormatInt(id, 10))
}

// read reads the cursor's time and ID; ok false when it is "" or can't be
// read, so the page starts at the newest.
func (c AuditCursor) read() (at time.Time, id int64, ok bool) {
	a, b, found := strings.Cut(string(c), "-")
	if !found {
		return time.Time{}, 0, false
	}
	ns, err := strconv.ParseInt(a, 10, 64)
	if err != nil || ns <= 0 {
		return time.Time{}, 0, false
	}
	id, err = strconv.ParseInt(b, 10, 64)
	if err != nil || id <= 0 {
		return time.Time{}, 0, false
	}
	return time.Unix(0, ns).UTC(), id, true
}

// AuditEvents returns up to limit (at most AuditEventsMax; less than 1 is
// AuditEventsMax) of repo's events of events.AuditKinds from the last
// AuditEventsKeep before now, newest first, after before (keyset paging on
// time and ID, no OFFSET), and the cursor of the next page ("" when this
// one is the last). Repository names are compared without case. A cursor
// that can't be read starts at the newest, never an error.
//
// It reads the events_audit index (lower(repo), kind, at DESC, id DESC):
// one short read per kind, merged in SQL, so the list of kinds stays in Go
// and a new kind needs no new index.
func (db *DB) AuditEvents(ctx context.Context, repo string, before AuditCursor, limit int, now time.Time) ([]events.Event, AuditCursor, error) {
	if limit < 1 || limit > AuditEventsMax {
		limit = AuditEventsMax
	}
	// Past the cursor's event, or from the newest when there is none.
	after := ""
	args := []any{repo, events.AuditKinds(), now.Add(-AuditEventsKeep), limit}
	if at, id, ok := before.read(); ok {
		after = " AND (at, id) < ($5, $6)"
		args = append(args, at, id)
	}
	rows, err := db.pool.Query(ctx, `SELECT e.id, e.at, e.repo, e.kind, e.agent, e.task, e.pr, e.detail, e.maker_id, e.maker, e.holder, e.launcher_id, e.account_id
		FROM unnest($2::text[]) AS k(kind)
		CROSS JOIN LATERAL (
			SELECT id, at, repo, kind, agent, task, pr, detail, maker_id, maker, holder, launcher_id, account_id FROM events
			WHERE lower(repo) = lower($1) AND kind = k.kind AND at > $3`+after+`
			ORDER BY at DESC, id DESC LIMIT $4) e
		ORDER BY e.at DESC, e.id DESC LIMIT $4`, args...)
	if err != nil {
		return nil, "", err
	}
	var lastAt time.Time
	var lastID int64
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (events.Event, error) {
		var e events.Event
		err := row.Scan(&lastID, &e.At, &e.Repo, &e.Kind, &e.Agent, &e.Task, &e.PR, &e.Detail, &e.MakerID, &e.Maker, &e.Holder, &e.Launcher, &e.AccountID)
		e.At = e.At.UTC()
		lastAt = e.At
		return e, err
	})
	if err != nil {
		return nil, "", err
	}
	if len(list) < limit {
		return list, "", nil
	}
	return list, auditCursor(lastAt, lastID), nil
}
