package route

import (
	"context"
	"testing"

	"github.com/mergepace/mergepace/internal/listcache"
)

// With the states full of one organization's entries, a new read gives up
// only the oldest, so the next hand-out reads only that reference (#3508).
func TestStatesEvictOldestPerOrganization(t *testing.T) {
	t.Parallel()
	sf := &stateFake{fake: orderFake(""), states: map[int]string{1: "open", 2: "open", 3: "open", 4: "open"}}
	r := newRouter(t, sf.fake)
	r.Src = sf
	r.states = listcache.NewLRU[stateKey, stateAt](3, 3, stateOwner)
	r.states.Put(stateKey{"other/app", 9}, stateAt{at: r.now(), state: refOpen})
	read := func(n int) {
		l := &stateLookup{r: r, ctx: context.Background(), repo: "Big/App", budget: 1}
		l.state(n)
	}
	read(1)
	read(2)
	read(3) // total 4 > 3: big's oldest (1) goes, other's entry stays
	if _, ok := r.stateOf("other/app", 9); !ok {
		t.Fatal("another organization's state was dropped")
	}
	if _, ok := r.stateOf("big/app", 1); ok {
		t.Fatal("the oldest state was kept")
	}
	if _, ok := r.stateOf("big/app", 2); !ok {
		t.Fatal("a recent state was dropped")
	}
	if _, ok := r.stateOf("big/app", 3); !ok {
		t.Fatal("the new state was not kept")
	}
}
