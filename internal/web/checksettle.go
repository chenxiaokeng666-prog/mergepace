package web

import (
	"context"
	"time"
)

// settlePoll is how often SettleChecks looks again while checks run.
const settlePoll = time.Millisecond

// ReconcileAtStart is the reconcile StartChecks starts in the background
// (startupChecks), run to its end here: the open pull requests of the
// installed repositories are queued once, spread over the first minutes. For
// a run on a fake clock, which settles the loop (SettleChecks) after it.
// Call it with the loop running.
func (s *Server) ReconcileAtStart(ctx context.Context) { s.startupChecks(ctx) }

// SettleChecks returns once the merge rules check loop (StartChecks) has
// nothing left to do now: no queued check is due on the server's clock (Now),
// none is running, no commit lookup is running or waiting and no brake recheck is running. A check that waits for a later time stays queued. It
// is for runs on a fake clock (the simulator), where the loop's own one
// second tick says nothing about the clock the checks are timed on: the
// loop is woken instead. It returns at once when the loop isn't running, and
// with ctx's error when ctx ends first.
func (s *Server) SettleChecks(ctx context.Context) error {
	q := s.queue()
	for {
		q.mu.Lock()
		if !q.looping {
			q.mu.Unlock()
			return nil
		}
		now := s.Now()
		// A listing is still queueing pull requests; a commit lookup (running
		// or waiting for a slot) is still reading the code host and will queue
		// the checks it finds. Leaving before it ends would put its calls in
		// this window or the next, so the same seed would count different calls.
		busy := len(q.running) > 0 || len(q.listing) > 0 || len(q.lookups) > 0 || len(q.waiting) > 0 || q.brakes > 0
		for _, j := range q.due {
			if !j.at.After(now) {
				busy = true
				break
			}
		}
		if !busy {
			q.mu.Unlock()
			return nil
		}
		if q.ran == nil {
			q.ran = make(chan struct{})
		}
		ran := q.ran
		q.mu.Unlock()
		select {
		case q.wake <- struct{}{}: // the loop looks at what is due now
		default:
		}
		t := time.NewTimer(settlePoll)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-ran:
			t.Stop()
		case <-t.C:
		}
	}
}

// WaitChecksLoop returns once StartChecks is running, or ctx ends.
func (s *Server) WaitChecksLoop(ctx context.Context) {
	q := s.queue()
	for {
		q.mu.Lock()
		on := q.looping
		q.mu.Unlock()
		if on || ctx.Err() != nil {
			return
		}
		t := time.NewTimer(settlePoll)
		select {
		case <-ctx.Done():
		case <-t.C:
		}
		t.Stop()
	}
}
