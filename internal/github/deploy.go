package github

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Deployment is a deployment as the deploy fact reads it (GitHub's
// deployments and environments).
type Deployment struct {
	ID  int64  `json:"id"`
	SHA string `json:"sha"`
	// Ref is what was deployed as the deployer named it: a branch, a tag
	// or a commit.
	Ref         string    `json:"ref"`
	Environment string    `json:"environment"`
	CreatedAt   time.Time `json:"created_at"`
}

// DeploymentStatus is a deployment's newest status: its state (success,
// failure, error, inactive, in_progress, queued, pending, waiting), the
// environment's address, when the deployer gave one, and the page of what
// made it (LogURL, or TargetURL in older statuses): for GitHub Actions,
// the job's page.
type DeploymentStatus struct {
	State          string    `json:"state"`
	EnvironmentURL string    `json:"environment_url"`
	LogURL         string    `json:"log_url"`
	TargetURL      string    `json:"target_url"`
	CreatedAt      time.Time `json:"created_at"`
}

// Deployments lists the repository's newest deployments, newest first, at
// most n (1 to 100); with sha set, only that commit's; with ref set, only
// those made for that ref (a branch name, or a tag or commit, as the
// deployer named it). Without the
// Deployments permission, or with deployments unknown to the repository,
// the list is empty (not an error): there is nothing to see.
func (c *Client) Deployments(ctx context.Context, owner, name, sha, ref string, n int) ([]Deployment, error) {
	n = min(max(n, 1), 100)
	q := ""
	if sha != "" {
		if !isCommit(sha) {
			return nil, errors.New("github: a commit is needed")
		}
		q = "&sha=" + url.QueryEscape(sha)
	}
	if ref != "" {
		q += "&ref=" + url.QueryEscape(ref)
	}
	var out []Deployment
	err := c.get(ctx, fmt.Sprintf("%s/deployments?per_page=%d%s", repoPath(owner, name), n, q), &out)
	if NoAccess(err) {
		return nil, nil
	}
	return out, err
}

// DeploymentState is deployment id's newest status; found is false when
// it has none yet.
func (c *Client) DeploymentState(ctx context.Context, owner, name string, id int64) (st DeploymentStatus, found bool, err error) {
	var out []DeploymentStatus
	err = c.get(ctx, fmt.Sprintf("%s/deployments/%d/statuses?per_page=1", repoPath(owner, name), id), &out)
	if NoAccess(err) {
		return DeploymentStatus{}, false, nil
	}
	if err != nil || len(out) == 0 {
		return DeploymentStatus{}, false, err
	}
	return out[0], true, nil
}

// isCommit reports whether sha looks like a commit: 7 to 64 hex digits.
func isCommit(sha string) bool {
	return len(sha) >= 7 && len(sha) <= 64 && isHex(strings.ToLower(sha))
}

// workflowFileName is a plain workflow file name (config's deploy.workflow).
var workflowFileName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}\.ya?ml$`)

// WorkflowRuns lists the newest runs of workflow file on branch (any
// event), newest first, at most n (1 to 100). A workflow the repository
// doesn't have, or Actions it can't read, is an empty list. While the
// repository's workflow run events arrive (KeepRuns), they are read from
// the runs kept from them, with no call to GitHub, as BranchRuns is.
func (c *Client) WorkflowRuns(ctx context.Context, owner, name, file, branch string, n int) ([]Run, error) {
	if !workflowFileName.MatchString(file) {
		return nil, fmt.Errorf("github: %q isn't a workflow file name", file)
	}
	n = min(max(n, 1), 100)
	kind := "workflow\n" + file + "\n" + branch
	if out, ok := c.keptRuns(ctx, kind, owner, name, n, func(r Run) bool {
		return r.Kind == "" && r.HeadBranch == branch && strings.HasSuffix(r.Path, "/"+file)
	}); ok {
		return out, nil
	}
	var batch struct {
		WorkflowRuns []Run `json:"workflow_runs"`
	}
	path := fmt.Sprintf("%s/actions/workflows/%s/runs?branch=%s&per_page=%d", repoPath(owner, name), url.PathEscape(file), url.QueryEscape(branch), n)
	err := c.get(ctx, path, &batch)
	if NoAccess(err) {
		return nil, nil
	}
	if err == nil {
		c.fillFeed(ctx, kind, owner, name, batch.WorkflowRuns, nil)
	}
	return batch.WorkflowRuns, err
}

// CommitRuns lists the GitHub Actions workflow runs of commit sha (any
// event), newest first, at most n (1 to 100). Actions it can't read is an
// empty list. While the repository's workflow run events arrive
// (KeepRuns), they are read from the runs kept from them, as BranchRuns is.
func (c *Client) CommitRuns(ctx context.Context, owner, name, sha string, n int) ([]Run, error) {
	if !isCommit(sha) {
		return nil, errors.New("github: a commit is needed")
	}
	n = min(max(n, 1), 100)
	kind := "commit\n" + strings.ToLower(sha)
	if out, ok := c.keptRuns(ctx, kind, owner, name, n, func(r Run) bool {
		return r.Kind == "" && strings.EqualFold(r.HeadSHA, sha)
	}); ok {
		return out, nil
	}
	var batch struct {
		WorkflowRuns []Run `json:"workflow_runs"`
	}
	err := c.get(ctx, fmt.Sprintf("%s/actions/runs?head_sha=%s&per_page=%d", repoPath(owner, name), url.QueryEscape(sha), n), &batch)
	if NoAccess(err) {
		return nil, nil
	}
	if err == nil {
		c.fillFeed(ctx, kind, owner, name, batch.WorkflowRuns, nil)
	}
	return batch.WorkflowRuns, err
}

// CommitResults are the check runs and commit statuses on commit sha from
// CI other than GitHub Actions (Kind RunCheck or RunStatus), without the
// check runs named skip (Mergepace's own).
func (c *Client) CommitResults(ctx context.Context, owner, name, sha, skip string) ([]Run, error) {
	if !isCommit(sha) {
		return nil, errors.New("github: a commit is needed")
	}
	_, out, err := c.commitResults(ctx, owner, name, sha, skip, false)
	return out, err
}

// RunJob is a GitHub Actions job of a run, as the deploy fact reads it.
type RunJob struct {
	ID          int64     `json:"id"`
	Status      string    `json:"status"`
	Conclusion  string    `json:"conclusion"`
	CompletedAt time.Time `json:"completed_at"`
}

// runJobsPath is the path of run id's jobs, one page of per: attempt's
// when attempt is above 0 (a finished attempt's answer never changes, so
// it is kept for good, #3695), else the latest attempt's.
func runJobsPath(owner, name string, id int64, attempt, per int) string {
	if attempt > 0 {
		return fmt.Sprintf("%s/actions/runs/%d/attempts/%d/jobs?per_page=%d", repoPath(owner, name), id, attempt, per)
	}
	return fmt.Sprintf("%s/actions/runs/%d/jobs?per_page=%d", repoPath(owner, name), id, per)
}

// RunJobs lists run id's jobs of attempt (0: its latest attempt), one page
// of at most maxRunJobs; all is false when the run has more. A finished
// attempt's jobs are read from GitHub once.
func (c *Client) RunJobs(ctx context.Context, owner, name string, id int64, attempt int) (jobs []RunJob, all bool, err error) {
	var batch struct {
		TotalCount int      `json:"total_count"`
		Jobs       []RunJob `json:"jobs"`
	}
	err = c.get(ctx, runJobsPath(owner, name, id, attempt, maxRunJobs), &batch)
	if err != nil {
		return nil, false, err
	}
	return batch.Jobs, batch.TotalCount <= len(batch.Jobs), nil
}
