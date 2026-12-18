package web

import (
	"context"

	"github.com/mergepace/mergepace/internal/config"
)

// RepoFileSettings is cfg with repo's own .mergepace.yml settings the
// router reads put on top (route.Router.RepoFile, #6598):
// handoff.open_pull_request and agents.authors. The file is read as
// RerunFailedOnMain reads it: kept per repository for statusIssueFresh and
// read again only when the default branch's head moved.
//
// Fail closed: no file, a file that can't be parsed, or no fresh read
// leaves cfg as it is, so a read that failed never turns anything on.
func (s *Server) RepoFileSettings(repo string, cfg config.Config) config.Config {
	if s == nil || s.RepoFiles == nil {
		return cfg
	}
	ctx, cancel := context.WithTimeout(context.Background(), startEventRead)
	defer cancel()
	a := s.repoAlertsFor(ctx, repo, statusIssueFresh)
	if s.Now().Sub(a.at) >= statusIssueFresh {
		return cfg
	}
	return a.Router.Apply(cfg)
}
