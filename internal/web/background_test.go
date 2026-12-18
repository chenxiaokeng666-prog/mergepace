package web

import (
	"sync/atomic"
	"testing"
)

// #3823: waitBackground returns only once every job goBackground started
// has ended, so a test can change what a page job reads afterwards.
func TestWaitBackgroundWaitsForJobs(t *testing.T) {
	t.Parallel()

	s := &Server{}
	release := make(chan struct{})
	var ended atomic.Int32
	for i := 0; i < 3; i++ {
		s.goBackground("test job", func() {
			<-release
			ended.Add(1)
		})
	}
	close(release)
	s.waitBackground()
	if n := ended.Load(); n != 3 {
		t.Fatalf("waitBackground returned with %d of 3 jobs ended", n)
	}
}
