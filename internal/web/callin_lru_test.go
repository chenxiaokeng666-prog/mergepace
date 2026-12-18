package web

import (
	"testing"

	"github.com/mergepace/mergepace/internal/listcache"
)

// With the start tiers full of one organization's starts, another
// organization's start keeps its tier (#3508).
func TestCallInTiersEvictPerOrganization(t *testing.T) {
	t.Parallel()
	c := listcache.NewLRU[string, string](3, 3, ownerOf)
	c.Put(callInKey("acme/app", "s-1"), "strong")
	c.Put(callInKey("Big/one", "s-2"), "standard")
	c.Put(callInKey("big/two", "s-3"), "standard")
	c.Put(callInKey("big/three", "s-4"), "light")
	if v, ok := c.Get(callInKey("acme/app", "s-1")); !ok || v != "strong" {
		t.Fatal("another organization's tier was dropped")
	}
	if _, ok := c.Get(callInKey("big/one", "s-2")); ok {
		t.Fatal("the busiest organization's oldest tier was kept")
	}
	if c.Len() != 3 {
		t.Fatalf("len = %d, want 3", c.Len())
	}
}
