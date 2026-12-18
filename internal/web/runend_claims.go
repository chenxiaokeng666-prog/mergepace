package web

import "context"

// releaseEndedClaims releases the claims the run of startID held in repo
// once its final report ends its start (#6499), so a run that crashed, hit
// its limit or forgot release_claim doesn't keep its task and files for the
// rest of the claim length. The rules are route.ReleaseEndedStart's. It
// reads the claims from the shared store, so any server copy that gets the
// report does it, and reads nothing from the git host.
func (s *Server) releaseEndedClaims(ctx context.Context, repo, startID string) {
	if s.Router == nil || s.Router.Leases == nil {
		return
	}
	gone := s.Router.ReleaseEndedStart(repo, startID)
	for _, l := range gone {
		s.Log.Info("usage: released the claim of a run that ended", "repo", repo, "task", l.Task, "agent", l.Agent)
	}
	if len(gone) > 0 {
		s.afterRelease(repo)
		s.Launch.kickIfLaunchers(repo)
	}
}
