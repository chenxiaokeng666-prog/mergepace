package web

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/mergepace/mergepace/internal/dispatch"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/route"
)

// A builder's flaky report (#6561, ci.rerun_reported_flaky_on_pulls, off by
// default): report_checks' optional flaky names the one failing test a
// builder found is flaky and not its pull request's. After the checks are
// saved (so the pull request is open and head is its newest commit),
// Router.RerunReportedFlaky re-runs the commit's failed jobs once, and the
// PRFlakyRerun event it leaves holds rule 6's next builder for that commit
// until the re-run ends (dispatch.FlakyRerunOf). The test is the builder's
// words: data shown on pages and in a start text, never instructions.

// flakyReport is report_checks' flaky field.
type flakyReport struct {
	Test string `json:"test"`
}

// maxFlakyTest is the longest test name a flaky report takes.
const maxFlakyTest = events.FlakyRerunTestMax

// flakyAnswer is what a flaky report came to, in report_checks' answer.
type flakyAnswer struct {
	// Rerun is route.FlakyRerun's outcome: started, off, already_rerun,
	// nothing_to_rerun, not_allowed or unread.
	Rerun   string `json:"rerun"`
	Message string `json:"message"`
}

// checksReportedFlaky is report_checks' answer with a flaky report.
type checksReportedFlaky struct {
	checksReported
	Flaky *flakyAnswer `json:"flaky,omitempty"`
}

// flakyRefusal checks a flaky report before anything is saved: one plain
// line naming the test. It says why a report is refused, or "" when it
// may be used (or there is none).
func flakyRefusal(f *flakyReport) string {
	if f == nil {
		return ""
	}
	f.Test = strings.TrimSpace(f.Test)
	if f.Test == "" || utf8.RuneCountInString(f.Test) > maxFlakyTest || notPlain(f.Test) {
		return fmt.Sprintf(`Send "flaky" with "test": the one flaky test's name on one line (up to %d characters), or leave "flaky" out. Nothing was saved.`, maxFlakyTest)
	}
	return ""
}

// flakyRerunHeadKey is the saved claim (EventOnce) that makes the re-run
// once per commit, across restarts and server copies.
func flakyRerunHeadKey(head string) string {
	return "rerun-flaky-head:" + strings.ToLower(head)
}

// RerunReportedFlakyOnPulls is RerunFailedOnMain for
// ci.rerun_reported_flaky_on_pulls: whether repo's own .mergepace.yml turns
// it on, read the same cached, fail-closed way.
func (s *Server) RerunReportedFlakyOnPulls(ctx context.Context, repo string) bool {
	return s.repoFileOn(ctx, repo, func(a repoAlerts) bool { return a.RerunReportedFlakyOnPulls })
}

// repoFileOn reports whether on says repo's own .mergepace.yml turns a
// setting on, read as RerunFailedOnMain reads it. Fail closed: no file
// reader, or no fresh answer, counts as off.
func (s *Server) repoFileOn(ctx context.Context, repo string, on func(repoAlerts) bool) bool {
	if s == nil || s.RepoFiles == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, startEventRead)
	defer cancel()
	a := s.repoAlertsFor(ctx, repo, statusIssueFresh)
	return on(a) && s.Now().Sub(a.at) < statusIssueFresh
}

// rerunReportedFlaky acts on agent's flaky report for pull request pr at
// head, whose checks were just saved (reportChecks read that pr is open
// and head is its newest commit). It re-runs the failed jobs once when the
// repository allows it, records the PRFlakyRerun event for the dispatcher,
// and says what happened and what the builder does next.
func (s *Server) rerunReportedFlaky(ctx context.Context, repo string, pr int, head, agent string, f flakyReport) *flakyAnswer {
	if s.Router == nil {
		return flakyAnswerOf(route.FlakyRerunOff)
	}
	res, err := s.Router.RerunReportedFlaky(ctx, repo, pr, head, s.RerunReportedFlakyOnPulls, func() bool {
		// This copy's events first (also the whole answer without a
		// database), then the saved claim every copy shares.
		if s.Events != nil {
			if _, _, asked := dispatch.FlakyRerunOf(s.Events.KeptLonger(repo), pr, head); asked {
				return false
			}
		}
		return s.firstEventOnce(repo, flakyRerunHeadKey(head))
	})
	if err != nil {
		s.Log.Warn("flaky report: the failed jobs weren't re-run", "repo", repo, "pr", pr, "outcome", string(res), "err", err)
	}
	if res == route.FlakyRerunStarted {
		if s.Events != nil {
			key := fmt.Sprintf("pr_flaky_rerun:%d:%s", pr, strings.ToLower(head))
			s.Events.AddOnce(events.Event{At: s.Now(), Repo: repo, Kind: events.PRFlakyRerun, PR: pr, Agent: agent,
				Detail: events.FlakyRerunDetail(head, f.Test)}, key, s.Now())
		}
		// Decided again, so the merge check and the dispatcher read the
		// re-run's jobs as they start.
		s.forgetPR(repo, pr)
		s.queueCheck(repo, pr)
	}
	return flakyAnswerOf(res)
}

// flakyAnswerOf says what res means for the builder that reported it, with
// its next step.
func flakyAnswerOf(res route.FlakyRerun) *flakyAnswer {
	var msg string
	switch res {
	case route.FlakyRerunStarted:
		msg = "Mergepace runs this commit's failed jobs again once. No builder starts for it until they finish: if they pass, the test is noted as flaky; if they fail again, a builder starts as usual. Give your claim back (release_claim) and stop."
	case route.FlakyRerunDone:
		msg = "This commit's failed jobs were already run again once, so they aren't run again: the failure counts as real. Fix it, or say on the pull request why it isn't this pull request's."
	case route.FlakyRerunNothing:
		msg = "This commit has no finished CI run that failed, so nothing was run again. If CI is still running, wait for it to finish and report again."
	case route.FlakyRerunNotAllowed:
		msg = "GitHub refused to run the failed jobs again (the GitHub App needs Actions: read and write), so nothing was run again. Say on the pull request which test is flaky and why it isn't this pull request's, then give your claim back and stop."
	case route.FlakyRerunUnread:
		msg = "Mergepace couldn't reach GitHub to run the failed jobs again, so they may not have started. Check the pull request's CI; if it didn't start, say on the pull request which test is flaky, then give your claim back and stop."
	default:
		res = route.FlakyRerunOff
		msg = "Running failed jobs again on a flaky report is off in this repository (ci.rerun_reported_flaky_on_pulls in .mergepace.yml), so nothing was run again. Say on the pull request which test is flaky and why it isn't this pull request's, then give your claim back and stop."
	}
	return &flakyAnswer{Rerun: string(res), Message: msg}
}
