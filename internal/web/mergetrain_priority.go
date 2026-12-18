package web

import (
	"context"
	"fmt"

	"github.com/mergepace/mergepace/internal/mergequeue"
)

// The merge train's order (#6552, part 2 of #6442): a ready pull request
// that holds files other tasks wait for goes first (mergequeue.HoldersFirst).
// The counts come from the router's queue, which is built from saved claims
// and open pull requests' Paths: no read of the code host. When they can't
// be read every count is 0 and the order is oldest first, as before.

// trainWaitingCounts is, per pull request, how many tasks wait only for its
// files; nil when none do or the queue can't be read.
func (s *Server) trainWaitingCounts(ctx context.Context, repo string) map[int]int {
	if f := s.train().waiting; f != nil {
		return f(ctx, repo)
	}
	if s.Router == nil {
		return nil
	}
	q, err := s.Router.Queue(ctx, repo)
	if err != nil {
		s.trainMarksWarn(repo, "merge train: couldn't read which tasks wait for files; the train goes oldest first", err)
		return nil
	}
	return pullBlockCounts(q.PullBlocks)
}

// trainFillWaiting sets Waiting on ready from trainWaitingCounts.
func (s *Server) trainFillWaiting(ctx context.Context, repo string, ready []mergequeue.Ready) {
	counts := s.trainWaitingCounts(ctx, repo)
	for i := range ready {
		ready[i].Waiting = counts[ready[i].Number]
	}
}

// trainFirstWords is the sentence saying which ready pull request goes
// first and why, " #12 goes first: 3 tasks wait for its files."; "" when the
// order is the usual oldest first.
func (s *Server) trainFirstWords(ctx context.Context, repo string, ready []mergequeue.Ready) string {
	rs := append([]mergequeue.Ready(nil), ready...)
	s.trainFillWaiting(ctx, repo, rs)
	first := mergequeue.HoldersFirst(rs)
	if len(first) == 0 || first[0].Waiting == 0 || first[0].Number == mergequeue.OldestReady(rs)[0].Number {
		return ""
	}
	n := first[0].Waiting
	noun := "tasks wait"
	if n == 1 {
		noun = "task waits"
	}
	return fmt.Sprintf(" #%d goes first: %d %s for its files.", first[0].Number, n, noun)
}
