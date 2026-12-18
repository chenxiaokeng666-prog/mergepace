package web

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/listcache"
)

// With the sweep's "facts read" marks full, a repository read a moment ago
// is still known and the oldest of the busiest organization goes instead
// (#3508): the sweep doesn't read every repository again at once.
func TestSweepFactsReadEvictsInsteadOfEmptying(t *testing.T) {
	t.Parallel()
	app, _, _ := sweepFixture(t, map[string]int{"acme/new": 1})
	app.KeepSweepFacts(newFakeSweepFacts())
	q := app.queue()
	q.mu.Lock()
	q.facts.read = listcache.NewLRU[string, bool](3, 3, ownerOf)
	q.facts.read.Put("other/app", true)
	q.facts.read.Put("big/one", true)
	q.facts.read.Put("big/two", true)
	q.mu.Unlock()

	app.loadSweepFacts(context.Background(), "Big/Three")

	q.mu.Lock()
	defer q.mu.Unlock()
	for key, want := range map[string]bool{"other/app": true, "big/one": false, "big/two": true, "big/three": true} {
		if _, ok := q.facts.read.Get(key); ok != want {
			t.Errorf("%s known = %v, want %v", key, ok, want)
		}
	}
	if q.facts.read.Len() != 3 {
		t.Errorf("len = %d, want 3", q.facts.read.Len())
	}
}

// With the woken marks full, a repository woken a moment ago stays marked
// (so a burst still makes one wake) and the oldest of the busiest
// organization goes instead of everything.
func TestSweepWokeEvictsInsteadOfEmptying(t *testing.T) {
	t.Parallel()
	app, _ := dueCheckSite(t)
	dueScheduler(t, app, newMemDueWork(), checkSweepJob)
	at := tickNow.Add(-time.Second)
	q := app.queue()
	q.mu.Lock()
	q.sweepWoke = listcache.NewLRU[string, time.Time](3, 3, ownerOf)
	q.sweepWoke.Put("other/app", at)
	q.sweepWoke.Put("big/one", at)
	q.sweepWoke.Put("big/two", at)
	q.mu.Unlock()

	app.wakeSweep("big/three")

	q.mu.Lock()
	defer q.mu.Unlock()
	for key, want := range map[string]bool{"other/app": true, "big/one": false, "big/two": true, "big/three": true} {
		if _, ok := q.sweepWoke.Get(key); ok != want {
			t.Errorf("%s woken known = %v, want %v", key, ok, want)
		}
	}
	if q.sweepWoke.Len() != 3 {
		t.Errorf("len = %d, want 3", q.sweepWoke.Len())
	}
}

// At the real cap, filling both marks past it keeps the most recent.
func TestSweepMarksStayBoundedAtCap(t *testing.T) {
	t.Parallel()
	c := listcache.NewLRU[string, bool](repoSweepMax, repoSweepMax, ownerOf)
	for i := 0; i <= repoSweepMax; i++ {
		c.Put(fmt.Sprintf("org/r%d", i), true)
	}
	if c.Len() != repoSweepMax {
		t.Fatalf("len = %d, want %d", c.Len(), repoSweepMax)
	}
	if _, ok := c.Get(fmt.Sprintf("org/r%d", repoSweepMax)); !ok {
		t.Fatal("the newest mark was lost")
	}
}
