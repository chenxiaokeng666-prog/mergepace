package github

import (
	"context"
	"strings"
)

// SetupOnly reports whether the CI failure on sha happened before any test
// ran: every failed GitHub Actions run on it has failed jobs whose only
// failed step is "Set up job" or the service-container step ("Initialize
// containers"), with no later step of the job having run. The code was
// never tested, so there is nothing for an agent to fix; the run needs
// running again.
//
// It reads what CleanupOnly reads (through failedJobsAll: no new request)
// and fails closed the same way: CI that isn't failing or isn't
// ci.ActionsOnly, more runs or more jobs than were read, an unreadable job
// list (the error is returned), a failed test step or any other failed,
// cancelled or unfinished job or step, and a failure with no step to show
// it give false. Step names are outside text used only as facts to match.
func (c *Client) SetupOnly(ctx context.Context, owner, name string, ci CI, runs ActionsRuns) (bool, error) {
	return c.failedJobsAll(ctx, owner, name, ci, runs, setupOnlyJobs)
}

// setupOnlyJobs reports whether jobs, a failed run's, failed only in a
// setup step with no test step run after it: see SetupOnly.
func setupOnlyJobs(jobs []cleanupJob) bool {
	passed := func(conclusion string) bool {
		return conclusion == "success" || conclusion == "skipped" || conclusion == "neutral"
	}
	bad := 0
	for _, j := range jobs {
		if j.Status == "completed" && passed(j.Conclusion) {
			continue
		}
		if j.Status != "completed" || j.Conclusion != "failure" {
			return false
		}
		setupFailed := false
		for _, st := range j.Steps {
			setup := st.Name == "Set up job" || st.Name == "Initialize containers"
			tidy := st.Name == "Complete job" || strings.HasPrefix(st.Name, "Post ")
			switch {
			case st.Status != "completed":
				return false
			case tidy:
				// clean-up runs whatever happened before it
			case setup && st.Conclusion == "failure":
				setupFailed = true
			case setup && passed(st.Conclusion), st.Conclusion == "skipped":
				// a setup step that passed, or any step that never ran
			default:
				return false // a real step ran, failed or was stopped
			}
		}
		if !setupFailed {
			return false
		}
		bad++
	}
	return bad > 0
}
