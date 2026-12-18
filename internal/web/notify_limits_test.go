package web

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/dispatch"
	"github.com/mergepace/mergepace/internal/notify"
)

func TestWatcherNotifiesLimitsToAdmins(t *testing.T) {
	t.Parallel()

	_, app, h, _ := signedInMergeSite(t)
	st := &viewersCount{Store: notify.NewMemory()}
	app.Notify = st
	app.App = nil
	ctx := context.Background()
	set := func(f func()) { h.mu.Lock(); f(); h.mu.Unlock() }
	start := time.Now()
	_ = st.SeeRepo(ctx, notify.Viewer{Person: 1, Login: "octo", Repo: "acme/app", Access: "admin", Seen: start})
	held := []dispatch.HeldReason{
		{Why: "20 of today's 24 starts are used.", Since: start, Code: dispatch.HeldBudgetNear, Used: 20, Limit: 24},
		{Why: "acme/app already has 1 reviewer at work (at most 1 at once, the “Reviewers at once” setting): #8 waits for one of them.",
			Since: start.Add(-time.Hour), Code: dispatch.HoldReviewParallel, Role: dispatch.RoleReviewer, PR: 8},
		{Why: "Starting agents is paused for acme/app.", Since: start.Add(-time.Hour), Code: dispatch.HoldPaused},
	}
	app.Launch.Held = func(repo string) []dispatch.HeldReason {
		if repo != "acme/app" {
			return nil
		}
		return held
	}
	set(func() { h.octo = "write" })
	app.notifyTick(ctx, newNotifyWatch(start))
	if items, _ := st.Items(ctx, 1, time.Time{}, 10); len(items) != 0 {
		t.Fatalf("write access got limit alerts: %+v", items)
	}
	set(func() { h.octo = "admin" })
	app.permMu.Lock()
	app.perms = nil
	app.permMu.Unlock()
	app.heldSent = heldSent{} // as an hour later: delivered again
	w := newNotifyWatch(start)
	app.notifyTick(ctx, w)
	w.stuckAt = time.Time{} // the next tick reads the holds again
	app.notifyTick(ctx, w)
	items, _ := st.Items(ctx, 1, time.Time{}, 10)
	kinds := map[string]int{}
	for _, it := range items {
		kinds[it.Kind]++
	}
	if len(items) != 2 || kinds[notify.KindBudgetNear] != 1 || kinds[notify.KindLimitHeld] != 1 {
		t.Fatalf("notifications %+v, want budget_near and limit_held once each", items)
	}
}

// viewersCount counts the store's Viewers reads: each limit alert
// delivered reads them once.
type viewersCount struct {
	notify.Store
	mu sync.Mutex
	n  int
}

func (v *viewersCount) Viewers(ctx context.Context, repo string, since time.Time) ([]notify.Viewer, error) {
	v.mu.Lock()
	v.n++
	v.mu.Unlock()
	return v.Store.Viewers(ctx, repo, since)
}

func (v *viewersCount) count() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.n
}

func TestWatcherSkipsLimitAlertsDelivered(t *testing.T) {
	t.Parallel()

	_, app, h, _ := signedInMergeSite(t)
	st := &viewersCount{Store: notify.NewMemory()}
	app.Notify = st
	app.App = nil
	ctx := context.Background()
	now := time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { return now }
	h.mu.Lock()
	h.octo = "admin"
	h.mu.Unlock()
	_ = st.SeeRepo(ctx, notify.Viewer{Person: 1, Login: "octo", Repo: "acme/app", Access: "admin", Seen: now})
	app.Launch.Held = func(string) []dispatch.HeldReason {
		return []dispatch.HeldReason{{Why: "20 of today's 24 starts are used.", Since: now, Code: dispatch.HeldBudgetNear, Used: 20, Limit: 24}}
	}
	app.notifyHeld(ctx, "acme/app")
	if items, _ := st.Items(ctx, 1, time.Time{}, 10); len(items) != 1 || items[0].Kind != notify.KindBudgetNear {
		t.Fatalf("notifications %+v, want budget_near", items)
	}
	first := st.count()
	if first == 0 {
		t.Fatal("the alert read no viewers")
	}
	now = now.Add(2 * time.Minute)
	app.notifyHeld(ctx, "acme/app")
	if got := st.count(); got != first {
		t.Errorf("the next tick read viewers again (%d reads, want %d)", got, first)
	}
	now = now.Add(heldSentFor)
	app.notifyHeld(ctx, "acme/app")
	if got := st.count(); got == first {
		t.Error("an hour later the alert wasn't delivered again")
	}
	if items, _ := st.Items(ctx, 1, time.Time{}, 10); len(items) != 1 {
		t.Errorf("notifications %+v, want one budget_near still", items)
	}
}

func TestHeldSentBounded(t *testing.T) {
	t.Parallel()

	var h heldSent
	now := time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC)
	for i := range heldSentMax + 5 {
		h.note(fmt.Sprint(i), now)
	}
	if h.atMap().Len() > heldSentMax {
		t.Errorf("%d remembered, want at most %d", h.atMap().Len(), heldSentMax)
	}
	if !h.recent(fmt.Sprint(heldSentMax+4), now) || h.recent(fmt.Sprint(heldSentMax+4), now.Add(heldSentFor)) {
		t.Error("the newest isn't recent, or still is after heldSentFor")
	}
}

func TestLimitHeldOncePerHoldAcrossRestartsAndCopies(t *testing.T) {
	_, app, h, _ := signedInMergeSite(t)
	st := notify.NewMemory()
	app.Notify = st
	app.App = nil
	ctx := context.Background()
	now := time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { return now }
	h.mu.Lock()
	h.octo = "admin"
	h.mu.Unlock()
	_ = st.SeeRepo(ctx, notify.Viewer{Person: 1, Login: "octo", Repo: "acme/app", Access: "admin", Seen: now})
	since := now.Add(-time.Hour) // saved by the first run, before the restart
	app.Launch.Held = func(string) []dispatch.HeldReason {
		return []dispatch.HeldReason{{Why: "acme/app already has 1 reviewer at work: #8 waits for one of them.",
			Since: since, Code: dispatch.HoldReviewParallel, Role: dispatch.RoleReviewer, PR: 8}}
	}
	limitHeld := func() int {
		t.Helper()
		items, err := st.Items(ctx, 1, time.Time{}, 10)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, it := range items {
			if it.Kind == notify.KindLimitHeld {
				n++
			}
		}
		return n
	}
	app.notifyHeld(ctx, "acme/app")
	if n := limitHeld(); n != 1 {
		t.Fatalf("%d limit_held notices, want 1", n)
	}
	// A restart, then another copy: nothing remembered in memory, the same
	// saved start.
	for _, name := range []string{"restart", "another copy"} {
		now = now.Add(5 * time.Minute)
		app.heldSent = heldSent{}
		app.notifyHeld(ctx, "acme/app")
		if n := limitHeld(); n != 1 {
			t.Fatalf("%s: %d limit_held notices, want still 1", name, n)
		}
	}
	// The hold ended and a new one has held for 30 minutes: one more.
	since = now
	now = now.Add(notify.LimitHeldAfter)
	app.heldSent = heldSent{}
	app.notifyHeld(ctx, "acme/app")
	if n := limitHeld(); n != 2 {
		t.Fatalf("a new hold: %d limit_held notices, want 2", n)
	}
}
