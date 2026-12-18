package web

// Which failing CI isn't the pull request's own (#6201), decided from what
// is already saved: no read of the code host.

import (
	"context"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/dispatch"
	"github.com/mergepace/mergepace/internal/route"
)

// failedTestNames are the tests the failed jobs name, one entry each. ok is
// false when they aren't all known (no jobs, a job without test names, or
// one naming dispatch.FailedTestsCut: there may be more): then nothing can
// be said about the failure (fail closed).
func failedTestNames(jobs []dispatch.FailedJob) (tests []string, ok bool) {
	if len(jobs) == 0 {
		return nil, false
	}
	for _, j := range jobs {
		if len(j.Tests) == 0 || len(j.Tests) >= dispatch.FailedTestsCut {
			return nil, false
		}
		tests = append(tests, j.Tests...)
	}
	return tests, true
}

// notMineOtherPRs is ci.not_mine_other_prs for repo (#6266): the
// repository's own file (read the cached, fail-closed way), else the
// server's, else 3. Anything it can't read gives 3's stricter side.
func (s *Server) notMineOtherPRs(ctx context.Context, repo string) int {
	var own int
	if s.RepoFiles != nil {
		ctx, cancel := context.WithTimeout(ctx, startEventRead)
		defer cancel()
		if a := s.repoAlertsFor(ctx, repo, statusIssueFresh); s.Now().Sub(a.at) < statusIssueFresh {
			own = a.NotMineOtherPRs
		}
	}
	var server config.NotMineOtherPRs
	if s.Router != nil {
		if cfg, err := s.Router.ConfigOf(repo); err == nil {
			server = cfg.CI.NotMineOtherPRs
		}
	}
	return config.NotMineOtherPRsFor(server, own)
}

// markNotMine sets CIFailure.NotMine on each failing pull request of f
// whose failure route.NotMine says isn't its own, from facts saved in this
// run or kept from an earlier one: the failing tests of each head (c.Failed,
// or the ones kept for its commit, keptFailed), the jobs failing on main
// (f.MainFailed, only while main is red), the other failing pull requests'
// heads (f.CIFailing: failing now, so inside the 24 hours) and the flaky
// jobs of the last 7 days (f.Flaky). Anything not read counts as unread, so
// the failure stays the pull request's own and a fixer starts as before.
// The fix-main pull request and a merge-train failure are never marked. It
// returns a new list and leaves f's alone.
func (s *Server) markNotMine(repo string, f dispatch.RepoFacts, otherPRs int) []dispatch.CIFailure {
	if len(f.CIFailing) == 0 {
		return f.CIFailing
	}
	failed := make([][]string, len(f.CIFailing))
	known := make([]bool, len(f.CIFailing))
	for i, c := range f.CIFailing {
		jobs := c.Failed
		if len(jobs) == 0 {
			jobs, _ = s.keptFailed(repo, c.Head)
		}
		failed[i], known[i] = failedTestNames(jobs)
	}
	base := route.NotMineFacts{OtherPRsNeeded: otherPRs}
	if main, ok := failedTestNames(f.MainFailed); ok && f.MainRed {
		base.MainRead, base.MainFailing = true, map[string]bool{}
		for _, t := range main {
			base.MainFailing[t] = true
		}
	}
	for _, k := range f.Flaky {
		for _, t := range k.Tests {
			if base.Flaky == nil {
				base.FlakyRead, base.Flaky = true, map[string]bool{}
			}
			base.Flaky[t] = true
		}
	}
	out := make([]dispatch.CIFailure, len(f.CIFailing))
	copy(out, f.CIFailing)
	for i, c := range out {
		if c.FixMain || c.TrainCheck != "" || c.NotMine != "" {
			continue
		}
		facts := base
		facts.Unfinished = s.headNoRunner(repo, c.PR, c.Head)
		if known[i] {
			facts.FailedTests = failed[i]
		}
		for j := range out {
			if j == i || !known[j] {
				continue
			}
			if facts.OtherPRs == nil {
				facts.OthersRead, facts.OtherPRs = true, map[string]int{}
			}
			seen := map[string]bool{}
			for _, t := range failed[j] {
				if !seen[t] {
					seen[t] = true
					facts.OtherPRs[t]++
				}
			}
		}
		out[i].NotMine = string(route.NotMine(facts))
	}
	return out
}
