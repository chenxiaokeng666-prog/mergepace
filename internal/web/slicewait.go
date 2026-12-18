package web

import "context"

// WaitBackground waits until every background job a page started, the due
// work a tick or a request ran, every launcher kick and the check queue's
// work due now on this server have finished, and returns ctx's error if ctx
// ends first. Tests use it (see
// settleBackground); it adds no wait to a normal request (#6138).
func (s *Server) WaitBackground(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		s.background.Wait()
		s.Launch.kicks.Wait()
		// The saved-page reads (Rules, Report, Team) run beside them: a view
		// that started one leaves it running, and it can still save a list
		// the next view then shows.
		s.rulesSnapFacts.WG.Wait()
		s.reportFacts.WG.Wait()
		s.teamFacts.WG.Wait()
		// Today's and Home's reads too: they run the stuck and check work
		// that reads the server's mode (a race on main otherwise).
		s.live.WG.Wait()
		s.orgLast.snap.WG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		return ctx.Err()
	}
	// Checks queued and due now, running or being listed; a check that
	// waits for a later time stays queued (SettleChecks). Returns at once
	// when the check loop isn't running.
	return s.SettleChecks(ctx)
}
