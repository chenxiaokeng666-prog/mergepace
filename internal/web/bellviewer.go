package web

import (
	"context"
	"net/http"
)

// viewerNeeds counts the Needs-you items only this viewer sees and
// needsNow (the same for everyone) leaves out, so the bell shows the same
// number as Today › Needs you: the finished token-key rotation (once, for a
// server admin) and GitHub calls running low (for an admin of the
// repository; repositories of one installation share the same text, so it
// counts once per text).
func (s *Server) viewerNeeds(ctx context.Context, r *http.Request, repos []string) int {
	n := 0
	if s.rotationNeedFor(r) != "" {
		n++
	}
	if len(repos) > orgReposMax {
		repos = repos[:orgReposMax]
	}
	seen := map[string]bool{}
	for _, repo := range repos {
		need := s.apiLimitNeedFor(ctx, repo)
		if need == nil || seen[need.Text] {
			continue
		}
		if ok, err := s.editAccess(ctx, r, repo, false); err == nil && ok {
			seen[need.Text] = true
			n++
		}
	}
	return n
}
