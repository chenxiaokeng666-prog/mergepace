package setupcheck

import (
	"context"
	"fmt"
	"testing"
)

// With the kept answers full of one organization's repositories, another
// organization's answer read a moment ago is not read again.
func TestDocsKeptEvictPerOrganization(t *testing.T) {
	t.Parallel()
	h := &docsHost{fakeHost: &fakeHost{}}
	r := &Runner{Host: h, Settings: docsSettings{}}
	ctx := context.Background()
	f := &Facts{Now: runAt}
	r.suggestDocs(ctx, "acme/app", f)
	if h.reads != 1 {
		t.Fatalf("first read made %d reads, want 1", h.reads)
	}
	for i := range maxDocsKept + 10 {
		r.suggestDocs(ctx, fmt.Sprintf("big/repo%d", i), &Facts{Now: runAt})
	}
	if n := r.docsCache().Len(); n > maxDocsKept {
		t.Fatalf("holds %d answers, want at most %d", n, maxDocsKept)
	}
	before := h.reads
	r.suggestDocs(ctx, "acme/app", &Facts{Now: runAt})
	if h.reads != before {
		t.Fatalf("acme/app was read again after another organization filled the cache: %d reads, want %d", h.reads, before)
	}
}
