package web

import (
	"testing"
	"time"
)

// waitSent waits until the receiver has got n digests and returns them.
// A save's slice of due work runs after the page is written, so a test
// that reads the receiver right after the response can look too early on
// a busy runner. It waits for each digest to arrive (no sleeping); the
// limit only decides when to give up and fail.
func (d *digestReceiver) waitSent(t *testing.T, n int) [][]byte {
	t.Helper()
	giveUp := time.After(time.Minute)
	for {
		if b, _ := d.got(); len(b) >= n {
			return b
		}
		select {
		case <-d.arrived:
		case <-giveUp:
			b, _ := d.got()
			return b
		}
	}
}
