package web

import (
	"testing"

	"github.com/mergepace/mergepace/internal/listcache"
	"github.com/mergepace/mergepace/internal/stats"
)

// A full phase table gives up the busiest organization's oldest, never
// another organization's, so no one's phase is worked out again (#3508).
func TestPhasesEvictPerOrganization(t *testing.T) {
	t.Parallel()
	_, app, _ := mergeSite(t)
	q := app.queue()
	q.mu.Lock()
	q.phases = listcache.NewLRU[string, seenPhase](3, 3, phaseOwner)
	q.mu.Unlock()
	p := stats.PhaseResult{Phase: stats.PhaseHeld, LineKind: stats.LineDefault}
	app.notePhase("acme/app", 1, "abc", p)
	app.notePhase("big/one", 1, "abc", p)
	app.notePhase("big/one", 2, "abc", p)
	app.notePhase("Big/One", 3, "abc", p)
	q.mu.Lock()
	defer q.mu.Unlock()
	if _, ok := q.phases.Get(checkKey("acme/app", 1)); !ok {
		t.Fatal("another organization's phase was dropped")
	}
	if _, ok := q.phases.Get(checkKey("big/one", 1)); ok {
		t.Fatal("the busiest organization's oldest phase was kept")
	}
	if _, ok := q.phases.Get(checkKey("big/one", 3)); !ok {
		t.Fatal("the new phase was not kept")
	}
	if q.phases.Len() != 3 {
		t.Fatalf("len = %d, want 3", q.phases.Len())
	}
}
