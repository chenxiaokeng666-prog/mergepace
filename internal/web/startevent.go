package web

import (
	"context"
	"time"
)

// startEventRead bounds one read of a repository's own .mergepace.yml for
// the start event (StartEventOn), inside the caller's own limit.
const startEventRead = 10 * time.Second

// StartEventOn reports whether repo turned the start event on
// (launch.start_event: true): in the server's own file, as each
// repository's settings read it (the router's ConfigFor), or in repo's own
// .mergepace.yml on its default branch (#1476), as the launch design and
// docs/launchers/start-event.md say to. It is the start event kind's
// Enabled.
//
// The repository's file is read as
// repoAlertsFor reads it for the status issue and Add agents › CI: kept per
// repository and used for statusIssueFresh, then checked against the
// default branch's head, and read again only when the head moved; a push
// that changes the file drops the kept read (labelAfterPush, forgetHead).
// So a launcher's starts cost no read beyond that cache.
//
// ctx is the caller's (a start or a request): once it is cancelled the
// read stops, and an unread file counts as off.
//
// Fail closed: no file, a file that can't be parsed, a value that isn't
// true, or a read that failed (no fresh answer, even if an older one said
// on) count as off.
func (s *Server) StartEventOn(ctx context.Context, repo string) bool {
	if s == nil {
		return false
	}
	if r := s.Router; r != nil && r.ConfigFor != nil {
		if c, err := r.ConfigFor(repo); err == nil && c.Launch.StartEvent {
			return true
		}
	}
	if s.RepoFiles == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, startEventRead)
	defer cancel()
	a := s.repoAlertsFor(ctx, repo, statusIssueFresh)
	// A read that failed returns the last good one unchanged, older than
	// statusIssueFresh: it doesn't count.
	return a.StartEvent && s.Now().Sub(a.at) < statusIssueFresh
}
