package route

import "testing"

// With one repository's wait texts at the cap, a text kept a moment ago is
// still there and another organization's texts are kept (#3508).
func TestResTextsEvictPerOrganization(t *testing.T) {
	t.Parallel()
	r := newRouter(t, baseFake())
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rememberResText("acme/app", 1, resText{at: now, found: true})
	for i := 0; i < maxPRWaits-1; i++ {
		r.rememberResText("big/one", i+1, resText{at: now, found: true})
	}
	r.rememberResText("big/one", maxPRWaits+1, resText{at: now, found: true})
	if _, ok := r.resText("acme/app", 1); !ok {
		t.Fatal("another organization's text was dropped")
	}
	if _, ok := r.resText("big/one", 1); ok {
		t.Fatal("the busiest organization's oldest text was kept")
	}
	if _, ok := r.resText("big/one", maxPRWaits+1); !ok {
		t.Fatal("the new text was not kept")
	}
	if _, ok := r.resText("big/one", maxPRWaits-1); !ok {
		t.Fatal("a text kept a moment ago was dropped")
	}
	if r.resTexts.Len() != maxPRWaits {
		t.Fatalf("len = %d, want %d", r.resTexts.Len(), maxPRWaits)
	}
}
