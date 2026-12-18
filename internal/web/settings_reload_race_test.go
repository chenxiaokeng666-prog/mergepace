package web

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/mergepace/mergepace/internal/levels"
	"github.com/mergepace/mergepace/internal/store"
)

// racedLevels is pendingLevels whose first save loses a race: another flush
// (a sweep, another request or copy) saves the same changes first, so this
// one is refused as a newer version (#6646).
type racedLevels struct {
	*pendingLevels
	raced atomic.Bool
	lost  atomic.Int32
}

func (r *racedLevels) Save(ctx context.Context, ref levels.Ref, who store.Who, changes []store.Change) (int64, error) {
	if r.raced.CompareAndSwap(false, true) {
		if _, err := r.pendingLevels.Save(ctx, ref, who, changes); err != nil {
			return 0, err
		}
		r.lost.Add(1)
	}
	return r.pendingLevels.Save(ctx, ref, who, changes)
}

func (r *racedLevels) SaveAsServer(ctx context.Context, ref levels.Ref, changes []store.Change) (int64, error) {
	return r.Save(ctx, ref, store.ServerWho, changes)
}

// A flush that loses the race to another flush isn't "still reading": it
// reads the level again, finds the stricter values there and goes on. Without
// the new try the save answered 503 "Ask again in a minute" (#6646).
func TestFlushPendingLosingARaceIsNotStillReading(t *testing.T) {
	t.Parallel()
	u := newUsageSite(t, "admin")
	rl := &racedLevels{pendingLevels: &pendingLevels{fakeLevels: heldLevels(u.app)}}
	u.app.UseLevels(func(context.Context) bool { return true }, func() LevelsStore { return rl })
	rl.set(&rl.org, levelsOrg, levels.ReviewParallel, levels.Entry{Value: 3})
	u.app.LevelsChanged()
	ctx := context.Background()
	if _, ok := u.app.recordPending(ctx, "acme/app", asServer, pendingHeld{agents: true, fewest: 1, most: 4, starts: 2, reviewers: 1}); !ok {
		t.Fatal("the stricter values weren't kept waiting")
	}
	if !u.app.flushPending(ctx, "acme/app") {
		t.Fatal("a flush that lost a race to another flush counted as unread (still reading)")
	}
	if rl.lost.Load() != 1 {
		t.Fatalf("the race wasn't made: %d", rl.lost.Load())
	}
	if a, ok := heldWritten(rl.fakeLevels)[levels.Agents].(levels.AgentRange); !ok || a.Most != 4 {
		t.Errorf("Most at the level = %v, want 4", a)
	}
	if rl.waiting() != 0 {
		t.Errorf("%d still waiting", rl.waiting())
	}
}
