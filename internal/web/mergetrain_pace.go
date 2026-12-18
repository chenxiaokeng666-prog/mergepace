package web

import (
	"context"

	"github.com/mergepace/mergepace/internal/pace"
)

// PaceTrains is route.Router.Trains: merge.train_size and the median
// minutes the repository's landed trains ran over the last pace.MergeWindow
// (#5872), when trains run there. 0, 0 when they don't, or no train landed
// yet: the merge ceiling then stays what it is without trains.
func (s *Server) PaceTrains(ctx context.Context, repo string) (int, float64) {
	if !s.trainOn(ctx, repo) {
		return 0, 0
	}
	size := s.train().opsFor(s).size(repo)
	ended, ok, err := s.trainHistoryFor(ctx, repo, s.Now().Add(-pace.MergeWindow))
	if !ok || err != nil {
		return 0, 0
	}
	return size, trainRunsOf(ended).Minutes
}
