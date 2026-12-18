package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Kinds of Run that aren't GitHub Actions workflow runs (Run.Kind). They
// have no jobs to read and no attempts.
const (
	// RunCheck is a check run, posted by any CI through the Checks API.
	RunCheck = "check"
	// RunStatus is a commit status, posted by CI such as Jenkins,
	// Buildkite, CircleCI or Travis.
	RunStatus = "status"
)

// branchCheckCommits is how many commits before a branch's head
// BranchChecks reads at most, for the checks still running on the head.
const branchCheckCommits = 3

// actionsApp is the GitHub App that posts GitHub Actions' check runs.
const actionsApp = "github-actions"

// NoAccess reports whether err is GitHub refusing a read because the app
// wasn't given the permission or the feature is off (403 or 404, not a
// rate limit).
func NoAccess(err error) bool {
	var ge *Error
	return errors.As(err, &ge) && (ge.Status == http.StatusForbidden || ge.Status == http.StatusNotFound) &&
		!strings.Contains(strings.ToLower(ge.Body), "rate limit")
}

// BranchChecks returns the check runs and commit statuses on a branch's
// head commit as Runs (Kind RunCheck or RunStatus; HeadSHA is their
// commit): the newest commit status of each name, and the newest check run
// of each name in each check suite (GitHub's filter=latest), so two suites
// or two attempts give two runs of one name. For a name still running on
// the head, it also returns its newest result on up to branchCheckCommits
// commits before it, so the branch's newest finished result of each name
// is there. Check runs named skip (Mergepace's own) are left out, and so
// are GitHub Actions' unless actions is true: BranchRuns reads those as
// workflow runs. Each commit's first 100 check runs and statuses are read.
func (c *Client) BranchChecks(ctx context.Context, owner, name, branch, skip string, actions bool) ([]Run, error) {
	head, out, err := c.commitResults(ctx, owner, name, branch, skip, actions)
	if err != nil || head == "" {
		return out, err
	}
	open := map[string]bool{} // kind and name of the results still running
	for _, r := range out {
		if r.Conclusion == "" {
			open[r.Kind+"\x00"+r.Name] = true
		}
	}
	if len(open) == 0 {
		return out, nil
	}
	var commits []struct {
		SHA string `json:"sha"`
	}
	path := fmt.Sprintf("%s/commits?sha=%s&per_page=%d", repoPath(owner, name), url.QueryEscape(head), branchCheckCommits+1)
	if err := c.get(ctx, path, &commits); err != nil {
		return nil, err
	}
	for i, cm := range commits {
		if i == 0 || cm.SHA == head || cm.SHA == "" || len(open) == 0 {
			continue
		}
		_, older, err := c.commitResults(ctx, owner, name, cm.SHA, skip, actions)
		if err != nil {
			return nil, err
		}
		for _, r := range older {
			key := r.Kind + "\x00" + r.Name
			if !open[key] {
				continue
			}
			out = append(out, r)
			if r.Conclusion != "" {
				delete(open, key)
			}
		}
	}
	return out, nil
}

// commitResults reads ref's check runs and combined status as Runs, and
// the commit ref is (empty when GitHub doesn't say).
func (c *Client) commitResults(ctx context.Context, owner, name, ref, skip string, actions bool) (string, []Run, error) {
	var st struct {
		SHA      string `json:"sha"`
		Statuses []struct {
			ID        int64     `json:"id"`
			State     string    `json:"state"`
			Context   string    `json:"context"`
			TargetURL string    `json:"target_url"`
			CreatedAt time.Time `json:"created_at"`
			UpdatedAt time.Time `json:"updated_at"`
		} `json:"statuses"`
	}
	head := ""
	if err := c.get(ctx, fmt.Sprintf("%s/commits/%s/status?per_page=100", repoPath(owner, name), url.PathEscape(ref)), &st); err != nil {
		if !NoAccess(err) {
			return "", nil, err
		}
		// Commit statuses (read) is optional: without it there are no
		// statuses to see, and the check runs still count.
		st.Statuses, head = nil, ref
	} else {
		head = st.SHA
	}
	sha := st.SHA
	if sha == "" {
		sha = ref
	}
	var out []Run
	for _, s := range st.Statuses {
		r := Run{ID: s.ID, Kind: RunStatus, Name: s.Context, HeadSHA: sha, CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt, HTMLURL: s.TargetURL}
		switch s.State {
		case "success":
			r.Status, r.Conclusion = "completed", "success"
		case "failure", "error":
			r.Status, r.Conclusion = "completed", "failure"
		default:
			r.Status = "in_progress"
		}
		out = append(out, r)
	}
	var runs struct {
		CheckRuns []struct {
			ID          int64      `json:"id"`
			Name        string     `json:"name"`
			HeadSHA     string     `json:"head_sha"`
			Status      string     `json:"status"`
			Conclusion  string     `json:"conclusion"`
			StartedAt   time.Time  `json:"started_at"`
			CompletedAt *time.Time `json:"completed_at"`
			HTMLURL     string     `json:"html_url"`
			App         struct {
				Slug string `json:"slug"`
			} `json:"app"`
		} `json:"check_runs"`
	}
	if err := c.get(ctx, fmt.Sprintf("%s/commits/%s/check-runs?per_page=100&filter=latest", repoPath(owner, name), url.PathEscape(sha)), &runs); err != nil {
		if !NoAccess(err) {
			return "", nil, err
		}
		// Checks isn't given to the app: keep the statuses read above.
		runs.CheckRuns = nil
	}
	for _, cr := range runs.CheckRuns {
		if (skip != "" && cr.Name == skip) || (!actions && cr.App.Slug == actionsApp) {
			continue
		}
		r := Run{ID: cr.ID, Kind: RunCheck, Name: cr.Name, HeadSHA: cr.HeadSHA, Status: cr.Status, CreatedAt: cr.StartedAt, UpdatedAt: cr.StartedAt, HTMLURL: cr.HTMLURL}
		if r.HeadSHA == "" {
			r.HeadSHA = sha
		}
		if cr.Status == "completed" {
			r.Conclusion = cr.Conclusion
			if cr.CompletedAt != nil {
				r.CreatedAt, r.UpdatedAt = *cr.CompletedAt, *cr.CompletedAt
			}
		}
		out = append(out, r)
	}
	return head, out, nil
}
