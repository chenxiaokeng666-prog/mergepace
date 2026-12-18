package route

import (
	"testing"
)

// A full runner-wait cache gives up the busiest organization's oldest read,
// never another organization's (#3508).
func TestRunnerWaitsEvictPerOrganization(t *testing.T) {
	t.Parallel()
	r := newRouter(t, baseFake())
	r.mu.Lock()
	w := r.waitsLocked()
	r.mu.Unlock()
	for i := 0; i < maxWaitsKept-1; i++ {
		w.Put("big/"+string(rune('a'+i%26))+string(rune('a'+i/26)), waitRead{at: now})
	}
	w.Put("acme/app", waitRead{at: now})
	w.Put("big/new", waitRead{at: now})
	if _, ok := w.Get("acme/app"); !ok {
		t.Fatal("another organization's runner wait was dropped")
	}
	if _, ok := w.Get("big/aa"); ok {
		t.Fatal("the busiest organization's oldest runner wait was kept")
	}
	if _, ok := w.Get("big/new"); !ok {
		t.Fatal("the new runner wait was not kept")
	}
	if w.Len() != maxWaitsKept {
		t.Fatalf("len = %d, want %d", w.Len(), maxWaitsKept)
	}
}
