package web

import (
	"context"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/dispatch"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/route"
)

// Paths optional (#6186): a ready task with no Paths waits up to an hour
// while a planner can write them. The router holds it (PlannerCanStart,
// route/paths_wait.go), Up next shows "Working out files for <task>…" (the
// queue's WaitsFor), and the dispatcher starts one planner for it
// (dispatch.RulePaths).

// plannerCanStart is route.Router.PlannerCanStart: true when repo's planner
// setting in force is questions_and_plans or above and a launcher serves the
// planner role. Settings or launchers Mergepace can't read count as false
// (fail closed): the task is then handed out as before, with the "no Paths
// line" reason.
func (s *Server) plannerCanStart(ctx context.Context, repo string) bool {
	cfg, ok := s.plannerSettingOf(repo)
	if !ok || config.PlannerRank(cfg.PlannerLevel()) < config.PlannerRank(config.PlannerQuestionsAndPlans) || s.Launch.Store == nil {
		return false
	}
	ls, err := s.Launch.Store.RepoLaunchers(ctx, repo)
	if err != nil {
		return false
	}
	for _, l := range ls {
		if l.ServesRole(launcher.RolePlanner) {
			return true
		}
	}
	return false
}

// pathsFacts sets f.PathsHeld to the tasks in queue that wait for a planner
// to write their Paths, oldest first as the queue lists them. Nothing is
// read beyond the queue the dispatcher already has. At the planner's
// questions_and_plans setting and up only (plannerCanStart holds the same).
func pathsFacts(f *dispatch.RepoFacts, queue route.Queue) {
	f.PathsHeld, f.PathsUnread = nil, false
	for _, q := range queue.Tasks {
		if q.WaitsForPaths() {
			f.PathsHeld = append(f.PathsHeld, dispatch.PlannerQuestion{Ref: q.Ref, At: q.Order})
		}
	}
}
