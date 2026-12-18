package route

import (
	"context"
	"testing"

	"github.com/mergepace/mergepace/internal/listcache"
)

// cacheSnapshot stores s as repo's cached snapshot, as a read would.
func (r *Router) cacheSnapshot(repo string, s *snapshot) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.snapCacheLocked().Put(repo, s)
}

// cached reports whether repo has a cached snapshot.
func (r *Router) cached(repo string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cachedLocked(repo) != nil
}

// A full snapshot cache gives up the busiest organization's least recently
// used snapshot, never another organization's: that one's next hand-out
// reads nothing again (#3508).
func TestSnapshotCacheEvictsPerOrganization(t *testing.T) {
	t.Parallel()
	f := baseFake()
	r := newRouter(t, f)
	r.cache = listcache.NewLRU[string, *snapshot](3, 3, repoOwner)
	ctx := context.Background()
	r.Next(ctx, "acme/app", "a1")
	for _, repo := range []string{"big/one", "big/two", "big/three"} {
		r.Next(ctx, repo, "b-"+repo)
	}
	if r.cache.Len() != 3 {
		t.Fatalf("%d snapshots cached, want the cap of 3", r.cache.Len())
	}
	if !r.cached("acme/app") {
		t.Fatal("another organization's snapshot was dropped")
	}
	if r.cached("big/one") || !r.cached("big/three") {
		t.Fatal("want the busiest organization's oldest dropped and its newest kept")
	}
	reads, pulls := f.reads, f.pulls
	r.Next(ctx, "acme/app", "a2")
	if f.reads != reads || f.pulls != pulls {
		t.Fatalf("acme/app was read again (%d→%d repo, %d→%d pull list reads), want its kept snapshot used",
			reads, f.reads, pulls, f.pulls)
	}
}

// Invalidate still drops the repository's snapshot, however it is spelled,
// and the next hand-out reads it again.
func TestSnapshotCacheInvalidateDrops(t *testing.T) {
	t.Parallel()
	f := baseFake()
	r := newRouter(t, f)
	ctx := context.Background()
	r.Next(ctx, "acme/app", "a1")
	r.Next(ctx, "other/app", "o1")
	if !r.cached("acme/app") {
		t.Fatal("no snapshot cached after a hand-out")
	}
	pulls := f.pulls
	r.Invalidate("Acme/App")
	if r.cached("acme/app") {
		t.Fatal("Invalidate kept the snapshot")
	}
	if !r.cached("other/app") {
		t.Fatal("Invalidate dropped another repository's snapshot")
	}
	r.Next(ctx, "acme/app", "a2")
	if f.pulls != pulls+1 {
		t.Fatalf("%d pull list reads after Invalidate, want %d", f.pulls, pulls+1)
	}
}
