package web

import (
	"testing"
	"time"
)

func TestSeenOwner(t *testing.T) {
	t.Parallel()
	for key, want := range map[string]string{
		"Acme/App#7":      "acme",
		"acme/app\x00abc": "acme",
		"Acme/App":        "acme",
		"other/x#1":       "other",
	} {
		if got := seenOwner(key); got != want {
			t.Errorf("seenOwner(%q) = %q, want %q", key, got, want)
		}
	}
}

// A full mark map drops its biggest organization's oldest marks, never
// another organization's.
func TestDispatchMarksEvictPerOrganization(t *testing.T) {
	t.Parallel()

	_, app, _, _ := notifySite(t)
	app.noteCIRead("other/app", 1, "abc")
	for i := 0; i < dispatchSeenMax+10; i++ {
		app.noteCIRead("acme/app", i+1, "abc")
	}
	if !app.ciReadSince("other/app", 1, "abc", time.Time{}) {
		t.Fatal("another organization's mark was dropped when acme filled the map")
	}
	if app.ciReadSince("acme/app", 1, "abc", time.Time{}) {
		t.Fatal("acme's oldest mark is still kept past the cap")
	}
	if !app.ciReadSince("acme/app", dispatchSeenMax+10, "abc", time.Time{}) {
		t.Fatal("acme's newest mark is missing")
	}
	q := app.queue()
	q.mu.Lock()
	defer q.mu.Unlock()
	if n := q.dispatch.ciRead.len(); n != dispatchSeenMax {
		t.Fatalf("%d marks kept, want %d", n, dispatchSeenMax)
	}
}
