package github

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
)

// The adapter's second Actions write call: POST .../actions/runs/{run_id}/
// rerun-failed-jobs, which starts again only the failed jobs of one workflow
// run (docs/design/launch/README.md, "Re-run once before calling main
// red"). Like dispatches in dispatch.go it needs the App permission
// Actions: read and write; dispatch_test.go lists these two as the only
// Actions writes in the package. Nothing calls it yet.

// RerunResult is what a re-run request came to, in plain outcomes.
type RerunResult string

const (
	// RerunStarted: GitHub started the failed jobs again (201 or 202).
	RerunStarted RerunResult = "started"
	// RerunNotAllowed: GitHub answered 403 or 404; the App most likely
	// lacks Actions: read and write on the repository.
	RerunNotAllowed RerunResult = "not_allowed"
	// RerunFailed: anything else.
	RerunFailed RerunResult = "failed"
)

// RerunFailedJobs asks GitHub to run the failed jobs of workflow run runID
// in repo (owner/name) again. It sends one request, never retried. The
// error is nil only for RerunStarted; it never holds GitHub's answer or a
// token.
func (c *Client) RerunFailedJobs(ctx context.Context, repo string, runID int64) (RerunResult, error) {
	owner, name, err := splitRepo(repo)
	if err != nil || runID <= 0 {
		return RerunFailed, errors.New("The re-run's repository or run isn't valid; this is a bug in Mergepace.")
	}
	path := repoPath(owner, name) + "/actions/runs/" + strconv.FormatInt(runID, 10) + "/rerun-failed-jobs"
	if err := c.before(ctx, path); err != nil {
		return RerunFailed, fmt.Errorf("Mergepace didn't re-run the failed jobs of run %d in %s: %w", runID, repo, err)
	}
	req, err := c.newRequest(ctx, http.MethodPost, path, nil)
	if err != nil {
		// newRequest has already taken the call back; do it once only.
		return RerunFailed, fmt.Errorf("Mergepace couldn't get a GitHub token for %s, so it didn't re-run the failed jobs. Check that the GitHub App is installed on it.", repo)
	}
	release, err := c.acquire(ctx, path)
	if err != nil {
		return RerunFailed, errors.New("Mergepace stopped before asking GitHub to re-run the failed jobs. Nothing was sent; try again later.")
	}
	defer release()
	c.noteWrite(path)
	resp, err := c.roundTrip(ctx, c.infoFor(path), req)
	if err != nil {
		return RerunFailed, fmt.Errorf("Mergepace couldn't reach GitHub to re-run the failed jobs of run %d in %s; they may not have started.", runID, repo)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10)) // never logged or kept
	code := resp.StatusCode
	if code == http.StatusCreated || code == http.StatusAccepted {
		c.after(ctx, path, resp, nil)
		return RerunStarted, nil
	}
	if lerr := c.after(ctx, path, resp, raw); lerr != nil {
		return RerunFailed, fmt.Errorf("GitHub's rate limit stopped the re-run of run %d in %s; Mergepace tries again after the limit resets.", runID, repo)
	}
	if code == http.StatusForbidden || code == http.StatusNotFound {
		return RerunNotAllowed, fmt.Errorf("GitHub refused to re-run the failed jobs of run %d in %s (%d). Check that the GitHub App has the Actions: read and write permission on it (docs/github-app.md).", runID, repo, code)
	}
	return RerunFailed, fmt.Errorf("GitHub answered %d; the failed jobs of run %d in %s weren't re-run. Try again later.", code, runID, repo)
}
