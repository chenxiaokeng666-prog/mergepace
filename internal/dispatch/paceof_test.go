package dispatch

import (
	"testing"
	"time"
)

func TestPaceOfBoundsTheMap(t *testing.T) {
	t.Parallel()
	type e struct{ active time.Time }
	var m map[string]*e
	now := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	active := func(p *e) time.Time { return p.active }
	first := func(n time.Time) *e { return &e{active: n} }
	a := PaceOf(&m, "a", now, 2, time.Hour, active, first)
	if a == nil || PaceOf(&m, "a", now, 2, time.Hour, active, first) != a {
		t.Fatal("a second call for the same key returns the same entry")
	}
	PaceOf(&m, "b", now, 2, time.Hour, active, first)
	if PaceOf(&m, "c", now, 2, time.Hour, active, first) != nil {
		t.Error("a full map of active entries refuses a new key")
	}
	if PaceOf(&m, "c", now.Add(2*time.Hour), 2, time.Hour, active, first) == nil || len(m) != 1 {
		t.Errorf("quiet entries are dropped to make room, map has %d", len(m))
	}
}
