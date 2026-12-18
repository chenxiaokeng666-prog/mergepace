package web

import (
	"context"
	"time"

	"github.com/mergepace/mergepace/internal/setupcheck"
)

// RerunFailedOnMain reports whether repo's own .mergepace.yml on its
// default branch turns ci.rerun_failed_on_main on, for the router
// (route.Router.RerunOn; the server's file is read there through its
// settings). The file is read as StartEventOn reads it: kept per repository
// for statusIssueFresh and read again only when the default branch's head
// moved, so a failing run on main costs no read beyond that cache.
//
// Fail closed: no file, a file that can't be parsed, a value that isn't
// true, or a read that failed (no fresh answer, even if an older one said
// on) count as off, so nothing is re-run.
func (s *Server) RerunFailedOnMain(ctx context.Context, repo string) bool {
	if s == nil || s.RepoFiles == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, startEventRead)
	defer cancel()
	a := s.repoAlertsFor(ctx, repo, statusIssueFresh)
	return a.RerunFailedOnMain && s.Now().Sub(a.at) < statusIssueFresh
}

// RerunStoppedOnPulls is RerunFailedOnMain for ci.rerun_stopped_on_pulls:
// whether repo's own .mergepace.yml turns it on, read the same cached,
// fail-closed way.
func (s *Server) RerunStoppedOnPulls(ctx context.Context, repo string) bool {
	if s == nil || s.RepoFiles == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, startEventRead)
	defer cancel()
	a := s.repoAlertsFor(ctx, repo, statusIssueFresh)
	return a.RerunStoppedOnPulls && s.Now().Sub(a.at) < statusIssueFresh
}

// RerunRefused notes how the re-run of main's failed jobs Mergepace just
// asked for went (route.Router.RerunRefused): refused when the code host
// answered it isn't allowed, accepted otherwise. It is kept with the Setup
// result (setupcheck.Noted), so every server copy and a restart show
// Setup's row; an event, never a read of the permission.
func (s *Server) RerunRefused(ctx context.Context, repo string, refused bool, at time.Time) {
	if s == nil {
		return
	}
	s.note(ctx, repo, setupcheck.Noted{RerunRefused: refused, RerunAt: at})
}

// rerunRow is Setup's "Re-running main's failed jobs isn't allowed" row
// (setupcheck.RerunRow): only while the last re-run was refused and repo
// still has ci.rerun_failed_on_main on. Whether it is on is read only after
// a refusal was noted, so a repository that never had one costs no read.
// Without the router, nothing is re-run: no row.
func (s *Server) rerunRow(ctx context.Context, repo string) (setupcheck.Row, bool) {
	n := s.noted(repo)
	if !n.RerunRefused || n.RerunAt.IsZero() || s.Router == nil {
		return setupcheck.Row{}, false
	}
	return setupcheck.RerunRow(s.Router.RerunOnFor(ctx, repo), n)
}

// rerunAllowed notes, for each of repos whose last re-run was refused,
// that the code host allows re-runs again as of at (the installation event
// that accepted the permission): Setup's "isn't allowed" row goes at once,
// not at the next failing run on main. An event, never a read; a
// repository with no refusal noted gets no write.
func (s *Server) rerunAllowed(ctx context.Context, repos []string, at time.Time) {
	if s == nil {
		return
	}
	for _, repo := range repos {
		if n := s.noted(repo); n.RerunRefused && at.After(n.RerunAt) {
			s.RerunRefused(ctx, repo, false, at)
		}
	}
}
