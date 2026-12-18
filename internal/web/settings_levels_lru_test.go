package web

import (
	"fmt"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/store"
)

// One organization filling the owners cache doesn't push out another
// organization's repository read a moment ago, so it isn't read from the
// code host again.
func TestLevelsOwnersKeepOtherOrganizations(t *testing.T) {
	t.Parallel()
	var l levelsState
	at := time.Unix(1000, 0)
	l.mu.Lock()
	l.ownerCache().Put("small/app", levelsOwner{repo: store.Repository{RepoID: "1"}, at: at})
	for i := 0; i < levelsCacheMax+10; i++ {
		l.ownerCache().Put(fmt.Sprintf("big/app%d", i), levelsOwner{repo: store.Repository{RepoID: "2"}, at: at})
	}
	defer l.mu.Unlock()
	if _, ok := l.ownerCache().Get("small/app"); !ok {
		t.Fatal("another organization's owner was lost when a big one filled the cache")
	}
	if n := l.ownerCache().Len(); n > levelsCacheMax {
		t.Fatalf("cache grew past its cap: %d", n)
	}
	if _, ok := l.ownerCache().Get(fmt.Sprintf("big/app%d", levelsCacheMax+9)); !ok {
		t.Fatal("the newest owner was lost")
	}
}
