package web

import (
	"fmt"
	"testing"

	"github.com/mergepace/mergepace/internal/listcache"
)

// With the found marks full of one organization's entries, another
// organization's entry seen a moment ago is not treated as new again
// (#3508).
func TestFoundChangedEvictsPerOrganization(t *testing.T) {
	t.Parallel()
	var p pickerCache
	p.found = listcache.NewLRU[string, [32]byte](3, 3, foundOwner)
	p.foundChanged("acme/app", [32]byte{1})
	for i := range 5 {
		p.foundChanged(fmt.Sprint("Big/r", i), [32]byte{1})
	}
	if !p.foundChanged("acme/app", [32]byte{2}) {
		t.Fatal("another organization's mark was dropped, so its change went unseen")
	}
	if p.found.Len() != 3 {
		t.Fatalf("len = %d, want 3", p.found.Len())
	}
}
