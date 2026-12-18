package web

import (
	"context"
	"errors"
	"testing"
	"time"
)

// taskSeenFake answers store.DB.TaskSeenTimes from a list; its launchers
// are a fakeLaunchers.
type taskSeenFake struct {
	*fakeLaunchers
	times      []time.Time
	fail       error
	from, upTo time.Time
}

func (f *taskSeenFake) TaskSeenTimes(_ context.Context, _ string, from, to time.Time) ([]time.Time, error) {
	f.from, f.upTo = from, to
	return f.times, f.fail
}

// The dispatcher reads when tasks were first seen over the last day; with
// no database, or a failed read, they count as unread, so every planner
// start still counts toward the daily limit (#4700).
func TestPlannerSeen(t *testing.T) {
	t.Parallel()
	h := newDispatchHost(t)
	now := h.clock()
	ctx := context.Background()

	fake := &taskSeenFake{fakeLaunchers: &fakeLaunchers{}, times: []time.Time{now.Add(-time.Hour)}}
	h.app.Launch.Store = fake
	got, unread := h.app.plannerSeen(ctx, "acme/app")
	if unread || len(got) != 1 || !got[0].Equal(now.Add(-time.Hour)) || !fake.from.Equal(now.Add(-24*time.Hour)) || !fake.upTo.Equal(now) {
		t.Errorf("read = %v, unread %v, from %v to %v", got, unread, fake.from, fake.upTo)
	}
	fake.fail = errors.New("db down")
	if got, unread := h.app.plannerSeen(ctx, "acme/app"); !unread || got != nil {
		t.Errorf("failed read = %v, unread %v; want unread", got, unread)
	}
	h.app.Launch.Store = &fakeLaunchers{}
	if _, unread := h.app.plannerSeen(ctx, "acme/app"); !unread {
		t.Error("a store that keeps no events reads as unread")
	}
}
