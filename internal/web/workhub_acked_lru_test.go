package web

import (
	"fmt"
	"testing"
)

// With the confirmed-start marks full, a start confirmed a moment ago
// still clears its hold at once: the oldest mark goes, not all (#3508).
func TestAckedStartsEvictOldest(t *testing.T) {
	t.Parallel()
	var h workHub
	h.init()
	for i := 0; i < ackedMax; i++ {
		h.ackedBy.Put(ackKey("acme/app", fmt.Sprint("s-", i)), ackedKey{repo: "acme/app", nonce: fmt.Sprint("n", i)})
	}
	h.ackedBy.Put(ackKey("acme/app", "S-NEW"), ackedKey{repo: "acme/app", nonce: "nnew"})
	h.held["n5"], h.held["nnew"], h.held["n0"] = true, true, true

	h.calledIn("acme/app", "s-5")
	h.calledIn("ACME/app", "s-new")
	if h.held["n5"] || h.held["nnew"] {
		t.Fatal("a start confirmed a moment ago didn't clear its hold")
	}
	h.calledIn("acme/app", "s-0")
	if !h.held["n0"] {
		t.Fatal("the oldest mark was kept")
	}
	if h.ackedBy.Len() != ackedMax {
		t.Fatalf("marks = %d, want %d", h.ackedBy.Len(), ackedMax)
	}
	// Another repository's start with the same ID lifts nothing.
	h.held["n7"] = true
	h.calledIn("acme/other", "s-7")
	if !h.held["n7"] {
		t.Fatal("a start of another repository lifted the hold")
	}
}
