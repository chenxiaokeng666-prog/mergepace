package web

import (
	"context"
	"strings"
)

// noteAlertEvent forgets what is kept of repo's open security alerts when
// a delivery says they changed (a Dependabot, code scanning or secret
// scanning alert), so the next merge decision or Setup read asks again
// (github.Client.ForgetSecurityAlerts), on every server copy when the
// database shares the change. Other deliveries change nothing.
func (s *Server) noteAlertEvent(ctx context.Context, event, repo string) {
	switch event {
	case "dependabot_alert", "code_scanning_alert", "secret_scanning_alert":
	default:
		return
	}
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || s.GitHub == nil {
		return
	}
	if err := s.GitHub.ForgetSecurityAlerts(ctx, owner, name); err != nil {
		// This copy forgot; the others read again within the time limit,
		// or at once when they can't read the mark either.
		s.Log.Warn("webhook: couldn't share an alert change with the other server copies", "repo", repo, "err", err)
	}
}
