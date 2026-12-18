package route

import (
	"testing"
)

// A full runner-lost cache gives up the busiest organization's oldest
// answer, never another organization's (#3508).
func TestRunnerLostEvictsPerOrganization(t *testing.T) {
	t.Parallel()
	r := newRouter(t, baseFake())
	r.mu.Lock()
	c := r.lostLocked()
	r.mu.Unlock()
	for i := 0; i < maxLostKept-1; i++ {
		c.Put("big/app#"+string(rune('a'+i%26))+string(rune('a'+i/26)), true)
	}
	c.Put("acme/app#1.1", true)
	c.Put("big/app#new", true)
	if _, ok := c.Get("acme/app#1.1"); !ok {
		t.Fatal("another organization's runner-lost answer was dropped")
	}
	if _, ok := c.Get("big/app#aa"); ok {
		t.Fatal("the busiest organization's oldest answer was kept")
	}
	if c.Len() != maxLostKept {
		t.Fatalf("len = %d, want %d", c.Len(), maxLostKept)
	}
}

// A full quarantine-miss cache keeps another organization's misses, so its
// next lookup still counts as missed and makes no extra read (#3508).
func TestQuarantineMissEvictsPerOrganization(t *testing.T) {
	t.Parallel()
	r := newRouter(t, baseFake())
	r.noteQuarantineMiss("acme/app", "TestOne")
	for i := 0; i < maxQuarantineMisses+10; i++ {
		r.noteQuarantineMiss("big/app", "T"+string(rune('a'+i%26))+string(rune('a'+(i/26)%26))+string(rune('a'+i/676)))
	}
	if !r.quarantineMissed("acme/app", "TestOne") {
		t.Fatal("another organization's quarantine miss was dropped")
	}
	if r.quarantineMissed("big/app", "Taaa") {
		t.Fatal("the busiest organization's oldest miss was kept")
	}
	r.mu.Lock()
	n := r.quarantineMiss.Len()
	r.mu.Unlock()
	if n != maxQuarantineMisses {
		t.Fatalf("len = %d, want %d", n, maxQuarantineMisses)
	}
}
