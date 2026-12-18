package web

import "time"

// clockAdvances returns once the wall clock reads later than it did on the
// call, so an event recorded next is stamped after one recorded before it.
// It waits for the clock's own next reading, never for a stretch of time.
func clockAdvances() {
	t0 := time.Now()
	for !time.Now().After(t0) {
	}
}
