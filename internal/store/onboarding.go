package store

import (
	"context"
	"strings"
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

// OnboardingTimes returns the earliest time repo's onboarding_step events
// name for the first run ("code"), the first task an agent took
// ("task_taken") and the first merged agent pull request ("first_merge").
// A step never recorded is the zero time. It is one small grouped read of
// three kinds of event, whatever the repository's age.
func (db *DB) OnboardingTimes(ctx context.Context, repo string) (code, taken, firstMerge time.Time, err error) {
	rows, err := db.pool.Query(ctx, `SELECT detail, min(at) FROM events
		WHERE lower(repo) = lower($1) AND kind = $2 AND detail IN ($3, $4, $5)
		GROUP BY detail`, strings.TrimSpace(repo), events.OnboardingStep, events.OnboardingCode, events.OnboardingTaskTaken, events.OnboardingFirstMerge)
	if err != nil {
		return code, taken, firstMerge, err
	}
	defer rows.Close()
	for rows.Next() {
		var step string
		var at time.Time
		if err := rows.Scan(&step, &at); err != nil {
			return time.Time{}, time.Time{}, time.Time{}, err
		}
		switch step {
		case events.OnboardingCode:
			code = at.UTC()
		case events.OnboardingTaskTaken:
			taken = at.UTC()
		case events.OnboardingFirstMerge:
			firstMerge = at.UTC()
		}
	}
	return code, taken, firstMerge, rows.Err()
}
