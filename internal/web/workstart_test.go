package web

import (
	"context"
	"testing"

	"github.com/mergepace/mergepace/internal/launcher"
)

// startLeftPending starts req on kind in the background and, once offered
// returns (the offer is where it goes: a worker's wait got it, or a lingering
// wait kept it), ends the dispatcher's wait as its time limit would and gives
// the outcome. It waits on that event, never on a real clock (#6670).
func startLeftPending(kind workerKind, l launcher.Launcher, req launcher.Request, offered func()) launcher.Outcome {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan launcher.Outcome, 1)
	go func() {
		out, _ := kind.Start(ctx, l, "", req)
		done <- out
	}()
	offered()
	cancel()
	return <-done
}

// notDue fails the test if s has queued a read of repo's offered starts. A
// notification only queues the read (under the hub's lock), so this is
// settled when OfferNotified returns.
func notDue(t *testing.T, s *Server, repo string) {
	t.Helper()
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	if s.hub.share != nil && s.hub.share.due[repo] {
		t.Fatalf("a read of %s's starts is queued, but nobody here waits for it", repo)
	}
}
