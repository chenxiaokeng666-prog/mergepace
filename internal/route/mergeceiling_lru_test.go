package route

import (
	"context"
	"testing"

	"github.com/mergepace/mergepace/internal/listcache"
)

// A full table of merge ceilings gives up the busiest organization's oldest,
// never another organization's: its next lookup makes no extra read (#3508).
func TestMergeCeilingsEvictPerOrganization(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	uf := &upToDateFake{fake: baseFake(), required: true, known: true}
	r, _ := ceilingRouter(t, uf, thirtyMerges())
	r.ceilings = listcache.NewLRU[string, ceilingRead](3, 3, repoOwner)

	for _, repo := range []string{"acme/app", "big/one", "big/two"} {
		r.mergeCeiling(ctx, repo, "main", now)
	}
	r.mergeCeiling(ctx, "Big/Three", "main", now)
	if r.ceilings.Len() != 3 {
		t.Fatalf("len = %d, want 3", r.ceilings.Len())
	}

	before := uf.reads
	r.mergeCeiling(ctx, "acme/app", "main", now)
	if uf.reads != before {
		t.Fatalf("another organization's ceiling was read again (%d extra reads)", uf.reads-before)
	}
	r.mergeCeiling(ctx, "big/one", "main", now)
	if uf.reads != before+1 {
		t.Fatalf("the busiest organization's oldest ceiling was kept (reads %d, want %d)", uf.reads, before+1)
	}
}
