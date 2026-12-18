package web

import (
	"testing"
	"time"
)

// #2358: a worker's wait is spread from the server's clock: a fixed now
// gives a fixed wait, within [0.8·d, d], never longer than asked.
func TestSpreadWaitFromServerClock(t *testing.T) {
	t.Parallel()

	const d = 50 * time.Second
	for _, now := range []time.Time{
		time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC),
		time.Date(2026, 11, 15, 12, 0, 7, 123456789, time.UTC),
		time.Unix(0, -12345), // before 1970: still never longer
		time.Unix(0, 0),
	} {
		got := spreadWait(now, d)
		if got != spreadWait(now, d) {
			t.Errorf("%v: not the same wait twice", now)
		}
		if got < d*4/5 || got > d {
			t.Errorf("%v: %v, want within [%v, %v]", now, got, d*4/5, d)
		}
	}
	// Two clocks a little apart spread differently.
	a := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	if spreadWait(a, d) == spreadWait(a.Add(3*time.Second+17), d) {
		t.Error("the spread doesn't follow the clock")
	}
	for _, d := range []time.Duration{0, -time.Second, 1, 4} {
		if got := spreadWait(a, d); got > d {
			t.Errorf("d=%v: %v, longer than asked", d, got)
		}
	}
	// Server.now follows Server.Now.
	s := &Server{Now: func() time.Time { return a }}
	if got := spreadWait(s.now(), d); got != spreadWait(a, d) {
		t.Errorf("server clock: %v", got)
	}
}
