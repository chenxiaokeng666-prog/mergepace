package web

import (
	"testing"

	"github.com/mergepace/mergepace/internal/listcache"
)

// Full of one organization's finished marks, the first run's list gives up
// that organization's oldest, never another organization's (#3508).
func TestFinishedMarksEvictPerOrganization(t *testing.T) {
	t.Parallel()
	var l labelTried
	l.finished = listcache.NewLRU[string, bool](3, 3, ownerOf)
	l.noteDone("acme/app")
	l.noteDone("big/one")
	l.noteDone("big/two")
	l.noteDone("Big/Three")
	if !l.wasDone("ACME/app") {
		t.Fatal("another organization's finished mark was dropped")
	}
	if l.wasDone("big/one") {
		t.Fatal("the busiest organization's oldest mark was kept")
	}
	if !l.wasDone("big/three") || !l.wasDone("big/two") {
		t.Fatal("a newer mark was dropped")
	}
	if l.finished.Len() != 3 {
		t.Fatalf("len = %d, want 3", l.finished.Len())
	}
}

// With nothing noted yet, nothing is done.
func TestFinishedMarksStartEmpty(t *testing.T) {
	t.Parallel()
	var l labelTried
	if l.wasDone("acme/app") {
		t.Fatal("done before it was noted")
	}
}
