package store

import (
	"context"
	"errors"
	"strings"
	"time"
)

// LastVisitKeep is how long a person's last visit to a repository is kept
// after their latest page load: a visit older than this is deleted, and
// the next one starts as a first visit.
const LastVisitKeep = 90 * 24 * time.Hour

// LastVisit records that person (a GitHub account ID) opened repo's Today
// page at now, and returns when they were last here before this visit:
// zero on their first visit (or the first after LastVisitKeep). A page
// load less than gap after their latest one belongs to the same visit, so
// it returns the same time again (a reload, or coming back from Undo,
// keeps the same list). The visit is kept per person and repository (any
// case), so every server copy and a restart read the same one. Visits not
// seen for LastVisitKeep are deleted on the way.
func (db *DB) LastVisit(ctx context.Context, repo string, person int64, now time.Time, gap time.Duration) (time.Time, error) {
	repo = strings.ToLower(strings.TrimSpace(repo))
	if repo == "" || person <= 0 {
		return time.Time{}, errors.New("A last visit needs a repository and a person.")
	}
	if gap < 0 {
		gap = 0
	}
	if _, err := db.pool.Exec(ctx, `DELETE FROM last_visits WHERE seen_at < $1`, now.Add(-LastVisitKeep)); err != nil {
		return time.Time{}, err
	}
	// In ON CONFLICT … DO UPDATE, last_visits.* are the values before the
	// update: a load past the gap moves since_at to the old seen_at. A
	// load older than the saved one (another copy's clock) moves nothing.
	var since *time.Time
	err := db.pool.QueryRow(ctx, `INSERT INTO last_visits (repo, person_id, since_at, seen_at) VALUES ($1, $2, NULL, $3)
		ON CONFLICT (repo, person_id) DO UPDATE SET
			since_at = CASE WHEN last_visits.seen_at < $4 THEN last_visits.seen_at ELSE last_visits.since_at END,
			seen_at = GREATEST(last_visits.seen_at, EXCLUDED.seen_at)
		RETURNING since_at`, repo, person, now, now.Add(-gap)).Scan(&since)
	if err != nil || since == nil {
		return time.Time{}, err
	}
	return *since, nil
}
