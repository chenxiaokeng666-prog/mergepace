package web

import (
	"context"
	"slices"

	"github.com/mergepace/mergepace/internal/mergequeue"
	"github.com/mergepace/mergepace/internal/store"
)

// trainStoppedMark is saved as a train's RetryCheck when the run before it
// was stopped (cancelled, runner lost): this run tests the same pull
// requests again. It is not a failed check, so it blames nobody and a pass
// shows no flaky check (trainRetryCheck).
const trainStoppedMark = "(stopped)"

// trainRetryCheck is run's RetryCheck as a failed check: "" when the run is
// only the second try of a stopped one.
func trainRetryCheck(run mergequeue.Running) string {
	if run.RetryCheck == trainStoppedMark {
		return ""
	}
	return run.RetryCheck
}

// trainStopped acts on repo's train whose CI run was stopped, not failed
// (trainCIDone), once: only the copy that moves the saved train from
// testing to landing. Nothing merges from it and nobody is blamed. The
// first time the same pull requests are tested again on a fresh train; a
// train that is itself a retry (stopped twice, or a single pull request's
// retry after a failure) ends, and its pull requests merge on their own
// again, as with trains off.
func (s *Server) trainStopped(ctx context.Context, repo string, run mergequeue.Running) {
	ts := s.trainStore()
	if ts == nil {
		return
	}
	ok, err := ts.MoveMergeTrain(ctx, repo, run.Number, store.MergeTrainTesting, store.MergeTrainLanding, s.Now())
	if err != nil || !ok {
		return // another copy acts on it
	}
	if run.RetryCheck != "" {
		s.Log.Info("merge train: its CI run was stopped again, so the train ends and its pull requests merge on their own", "repo", repo, "train", run.Number, "prs", run.Numbers())
		s.trainEnd(ctx, repo, run, "stopped")
		s.trainRequeue(repo, run.AllPulls())
		return
	}
	s.Log.Info("merge train: its CI run was stopped, so the same pull requests are tested again", "repo", repo, "train", run.Number, "prs", run.Numbers())
	s.trainNext(ctx, repo, run, "stopped", func(r mergequeue.Running) mergequeue.Next {
		return mergequeue.Next{Halves: append([][]mergequeue.TrainPull{slices.Clone(r.Pulls)}, r.Halves...), RetryCheck: trainStoppedMark}
	})
}
