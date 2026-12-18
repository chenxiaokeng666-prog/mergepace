package web

import (
	"fmt"
	"testing"
)

// With the caches full of one organization's repositories, another
// organization's head and failed offer are kept.
func TestCIOfferChecksEvictPerOrganization(t *testing.T) {
	t.Parallel()
	var c ciOfferChecks
	c.noteHead("calm/repo", "h1")
	c.setFailed("calm/repo", true)
	for i := 0; i < maxCIHeads+10; i++ {
		r := fmt.Sprintf("busy/r%d", i)
		c.noteHead(r, "h")
		c.setFailed(r, true)
	}
	if !c.lookedAt("calm/repo", "h1") || !c.isFailed("calm/repo") {
		t.Error("the other organization's entries were dropped")
	}
	if c.lookedAt("busy/r0", "h") || c.isFailed("busy/r0") {
		t.Error("the busy organization's oldest entries were kept")
	}
	if n := c.headMap().Len(); n != maxCIHeads {
		t.Errorf("heads hold %d, want %d", n, maxCIHeads)
	}
	if n := c.failedMap().Len(); n != maxCIHeads {
		t.Errorf("failed holds %d, want %d", n, maxCIHeads)
	}
}
