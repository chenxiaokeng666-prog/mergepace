package web

import "testing"

// With the IDs full, the one looked up most recently is kept when another
// is added, and the one used longest ago goes (#3508).
func TestAdderIDMemoEvictsOldestFirst(t *testing.T) {
	t.Parallel()
	m := newAdderIDMemo(3)
	m.keep(adderIDMemoKey("l1", "a"), 1)
	m.keep(adderIDMemoKey("l2", "b"), 2)
	m.keep(adderIDMemoKey("l3", "c"), 3)
	if got := m.get(adderIDMemoKey("l1", "A")); got != 1 {
		t.Fatalf("first ID = %d, want 1", got)
	}
	m.keep(adderIDMemoKey("l4", "d"), 4)
	if got := m.get(adderIDMemoKey("l1", "a")); got != 1 {
		t.Fatalf("the ID looked up last was dropped (%d)", got)
	}
	if got := m.get(adderIDMemoKey("l2", "b")); got != 0 {
		t.Fatalf("the oldest ID is still kept (%d)", got)
	}
	if got := m.get(adderIDMemoKey("l3", "c")); got != 3 {
		t.Fatalf("another ID was dropped too (%d)", got)
	}
	if m.ids.Len() != 3 {
		t.Fatalf("len = %d, want 3", m.ids.Len())
	}
}
