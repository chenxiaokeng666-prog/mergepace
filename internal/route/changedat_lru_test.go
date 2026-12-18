package route

import (
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/listcache"
)

// A full table of change times gives up the busiest organization's oldest,
// never another organization's (#3508).
func TestChangedAtEvictsPerOrganization(t *testing.T) {
	t.Parallel()
	r := newRouter(t, baseFake())
	r.changedAt = listcache.NewLRU[string, time.Time](3, 3, repoOwner)
	r.changedAt.Put("acme/app", now)
	r.changedAt.Put("big/one", now)
	r.changedAt.Put("big/two", now)
	r.Changed("Big/Three", Change{})
	if _, ok := r.changedAt.Get("acme/app"); !ok {
		t.Fatal("another organization's change time was dropped")
	}
	if _, ok := r.changedAt.Get("big/one"); ok {
		t.Fatal("the busiest organization's oldest change time was kept")
	}
	if _, ok := r.changedAt.Get("big/three"); !ok {
		t.Fatal("the new change time was not kept")
	}
	if r.changedAt.Len() != 3 {
		t.Fatalf("len = %d, want 3", r.changedAt.Len())
	}
}

// The last snapshots, when full, also drop the busiest organization's
// oldest, not everything.
func TestKeepLastEvictsPerOrganization(t *testing.T) {
	t.Parallel()
	r := newRouter(t, baseFake())
	r.last = map[string]*snapshot{}
	for i := 0; i < maxLast-1; i++ {
		r.last["big/"+time.Duration(i).String()] = &snapshot{at: now.Add(time.Duration(i) * time.Second)}
	}
	r.last["acme/app"] = &snapshot{at: now.Add(-time.Hour)}
	r.mu.Lock()
	r.keepLast("big/new", &snapshot{at: now})
	r.mu.Unlock()
	if r.last["acme/app"] == nil {
		t.Fatal("another organization's snapshot was dropped")
	}
	if r.last["big/0s"] != nil || r.last["big/new"] == nil || len(r.last) != maxLast {
		t.Fatalf("want big's oldest gone, new kept, len %d; got len %d", maxLast, len(r.last))
	}
}
