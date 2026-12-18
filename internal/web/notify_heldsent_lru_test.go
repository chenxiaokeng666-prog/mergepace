package web

import (
	"fmt"
	"testing"
	"time"
)

// With the marks full of one organization's repositories, another
// organization's mark is kept, so its notice isn't sent twice.
func TestHeldSentEvictsPerOrganization(t *testing.T) {
	t.Parallel()
	var h heldSent
	now := time.Unix(1000, 0)
	h.note("calm/repo|held", now)
	for i := 0; i < heldSentMax+10; i++ {
		h.note(fmt.Sprintf("busy/r%d|held", i), now)
	}
	if !h.recent("calm/repo|held", now.Add(time.Minute)) {
		t.Error("the other organization's mark was dropped")
	}
	if n := h.atMap().Len(); n != heldSentMax {
		t.Errorf("holds %d, want %d (oldest of the busy one evicted, not cleared)", n, heldSentMax)
	}
	if h.recent("busy/r0|held", now) {
		t.Error("the busy organization's oldest mark was kept")
	}
	if h.recent("calm/repo|held", now.Add(heldSentFor)) {
		t.Error("a mark past heldSentFor still counts")
	}
}
