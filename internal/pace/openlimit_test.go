package pace

import (
	"strings"
	"testing"
)

func TestOpenLimitWithWaiting(t *testing.T) {
	t.Parallel()
	o := OpenLimitOf(Signals{Merges: 168, OpenPulls: 3}, Limits{Max: 2}) // limit 2
	if !o.Reached() {
		t.Fatal("3 open, limit 2: want reached")
	}
	w := o.WithWaiting([]int{9, 7})
	if w.Open != 1 || w.Reached() {
		t.Fatalf("with 2 waiting: %+v, want 1 open, not reached", w)
	}
	if o.Open != 3 || len(o.Waiting) != 0 {
		t.Fatalf("original changed: %+v", o)
	}
	held := OpenLimitOf(Signals{Merges: 168, OpenPulls: 5}, Limits{Max: 2}).WithWaiting([]int{9, 7})
	if !held.Reached() || !strings.Contains(held.Hold(), "2 more wait for a person and don't count: #7, #9.") {
		t.Fatalf("hold: %q", held.Hold())
	}
	if h := o.Hold(); strings.Contains(h, "wait for a person") {
		t.Fatalf("no waiting, hold names them: %q", h)
	}
}
