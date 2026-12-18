package route

import (
	"testing"

	"github.com/mergepace/mergepace/internal/listcache"
)

// With the agent-rules file lists full of one organization's repositories,
// another organization's list is kept, and a changed tree replaces the old
// list (#3508).
func TestRulesInEvictsPerOrganization(t *testing.T) {
	t.Parallel()
	r := newRouter(t, baseFake())
	r.rulesIn = listcache.NewLRU[string, rulesTree](3, 3, repoOwner)
	r.rulesIn.Put("acme/app", rulesTree{files: []string{"agents.md"}})
	r.rulesIn.Put("big/one", rulesTree{})
	r.rulesIn.Put("big/two", rulesTree{})
	r.mu.Lock()
	r.rulesInLocked().Put("big/three", rulesTree{})
	r.mu.Unlock()
	if c, ok := r.rulesIn.Get("acme/app"); !ok || len(c.files) != 1 {
		t.Fatal("another organization's list was dropped")
	}
	if _, ok := r.rulesIn.Get("big/one"); ok {
		t.Fatal("the busiest organization's oldest list was kept")
	}
	if _, ok := r.rulesIn.Get("big/three"); !ok || r.rulesIn.Len() != 3 {
		t.Fatalf("new list missing or len = %d", r.rulesIn.Len())
	}
	// A changed tree replaces the old list for the same repository.
	r.rulesIn.Put("acme/app", rulesTree{files: []string{"claude.md", "agents.md"}})
	if c, _ := r.rulesIn.Get("acme/app"); len(c.files) != 2 || r.rulesIn.Len() != 3 {
		t.Fatalf("replaced list = %v, len %d", c.files, r.rulesIn.Len())
	}
}
