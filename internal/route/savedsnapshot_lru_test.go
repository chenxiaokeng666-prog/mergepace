package route

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/listcache"
	"github.com/mergepace/mergepace/internal/store"
)

// countParts counts the reads of saved parts.
type countParts struct {
	*memSnapshots
	mu sync.Mutex
	n  int
}

func (c *countParts) SnapshotParts(ctx context.Context, repo string, since time.Time) ([]store.SnapshotPart, error) {
	c.mu.Lock()
	c.n++
	c.mu.Unlock()
	return c.memSnapshots.SnapshotParts(ctx, repo, since)
}

func (c *countParts) reads() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := c.n
	c.n = 0
	return n
}

// With the loaded marks full of one organization's repositories, another
// organization's repository loaded a moment ago doesn't load its saved
// snapshot from the database again (#3508).
func TestSavedLoadedMarksEvictPerOrganization(t *testing.T) {
	t.Parallel()
	r := newRouter(t, baseFake())
	db := &countParts{memSnapshots: &memSnapshots{}}
	r.Saved = db
	r.saved.loaded = listcache.NewLRU[string, bool](3, 3, repoOwner)
	ctx := context.Background()

	r.loadSaved(ctx, "acme/app", time.Minute)
	for _, repo := range []string{"big/one", "big/two", "big/three"} {
		r.loadSaved(ctx, repo, time.Minute)
	}
	if n := db.reads(); n != 4 {
		t.Fatalf("first loads read the database %d times, want 4", n)
	}
	r.loadSaved(ctx, "acme/app", time.Minute)
	if n := db.reads(); n != 0 {
		t.Fatalf("the other organization's repository loaded again (%d reads)", n)
	}
	r.loadSaved(ctx, "big/one", time.Minute)
	if n := db.reads(); n != 1 {
		t.Fatalf("the busiest organization's oldest mark was kept (%d reads)", n)
	}
}

// The seeds and the open-branch counts, when full, give up the busiest
// organization's oldest, not everything.
func TestSavedSeedsAndWasEvictPerOrganization(t *testing.T) {
	t.Parallel()
	r := newRouter(t, baseFake())
	r.saved.seed = listcache.NewLRU[string, *snapshot](3, 3, repoOwner)
	r.saved.was = listcache.NewLRU[string, map[string]int](3, 3, repoOwner)
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, k := range []string{"acme/app", "big/one", "big/two", "big/three"} {
		r.saved.seed.Put(k, &snapshot{})
		r.saved.was.Put(k, map[string]int{"b": 1})
	}
	// Full at 3: acme/app is the only one of its organization, so big's
	// oldest (big/one) goes, never acme/app.
	if r.takeSeed("acme/app") == nil || r.takeWas("acme/app") == nil {
		t.Fatal("another organization's entry was dropped")
	}
	if r.takeSeed("big/one") != nil || r.takeWas("big/one") != nil {
		t.Fatal("the busiest organization's oldest entry was kept")
	}
	if r.takeSeed("big/three") == nil || r.takeWas("big/three") == nil {
		t.Fatal("the newest entries were lost")
	}
	if r.takeSeed("big/three") != nil || r.takeWas("big/three") != nil {
		t.Fatal("an entry was handed out twice")
	}
	if r.saved.seed.Len() > 3 || r.saved.was.Len() > 3 {
		t.Fatal("a cache grew past its cap")
	}
}
