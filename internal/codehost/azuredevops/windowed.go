package azuredevops

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mergepace/mergepace/internal/codehost"
)

var _ codehost.Windowed = (*Adapter)(nil)

// maxWindowPages is the most pages one history read asks for, for each list
// it reads. A window with more is an error, never a shorter list taken for
// the whole one.
const maxWindowPages = 50

// timeArg writes a time the way Azure DevOps reads it in a query.
func timeArg(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

// ChangesBetween lists the pull requests open at some point in [from, to):
// created before to and not closed before from. It reads two lists, each
// cut by time on the server: the pull requests still active that were
// created before to, and those completed or abandoned that closed since
// from. A pull request that Azure DevOps gives no creation time, or no
// closing time once it is closed, is an error: it can't be placed.
func (a *Adapter) ChangesBetween(ctx context.Context, repoID string, from, to time.Time) ([]codehost.Change, error) {
	base, err := a.repoURL(repoID)
	if err != nil {
		return nil, err
	}
	lists := []url.Values{
		{"searchCriteria.status": {"active"}, "searchCriteria.queryTimeRangeType": {"created"}, "searchCriteria.maxTime": {timeArg(to)}},
		{"searchCriteria.status": {"all"}, "searchCriteria.queryTimeRangeType": {"closed"}, "searchCriteria.minTime": {timeArg(from)}},
	}
	seen := map[int]bool{}
	var out []codehost.Change
	for _, crit := range lists {
		for page := 0; ; page++ {
			if page >= maxWindowPages {
				return nil, errTooBig
			}
			var list struct {
				Value []prJSON `json:"value"`
			}
			q := url.Values{"$top": {strconv.Itoa(pageSize)}, "$skip": {strconv.Itoa(page * pageSize)}}
			for k, v := range crit {
				q[k] = v
			}
			if err := a.get(ctx, base+"/pullrequests", q, &list); err != nil {
				return nil, fail(err)
			}
			for _, p := range list.Value {
				c, err := a.change(p, repoID)
				if err != nil {
					return nil, err
				}
				if c.Created.IsZero() || (c.State != codehost.ChangeOpen && c.Closed.IsZero()) {
					return nil, errAnswer
				}
				// The window check again here: the server's cut is a
				// help, not what the answer rests on.
				if !c.Created.Before(to) || (!c.Closed.IsZero() && c.Closed.Before(from)) || seen[c.Number] {
					continue
				}
				seen[c.Number] = true
				out = append(out, c)
			}
			if len(list.Value) < pageSize {
				break
			}
		}
	}
	return out, nil
}

// RunsBetween lists the pipeline runs queued in [from, to) on branch, or on
// every branch when branch is "". Azure DevOps cuts the list by time and
// branch; the window is checked again on what comes back. A run with no
// queue time can't be placed and is an error.
func (a *Adapter) RunsBetween(ctx context.Context, repoID, branch string, from, to time.Time) ([]codehost.Run, error) {
	if strings.HasPrefix(branch, "refs/") || strings.ContainsFunc(branch, isControl) {
		return nil, codehost.ErrNotFound
	}
	base, err := a.repoURL(repoID)
	if err != nil {
		return nil, err
	}
	r, err := a.repo(ctx, base) // once for the whole read: it names the project
	if err != nil {
		return nil, err
	}
	u := a.base + "/" + url.PathEscape(strings.ToLower(r.Project.ID)) + "/_apis/build/builds"
	var out []codehost.Run
	token := ""
	for page := 0; page < maxWindowPages; page++ {
		q := url.Values{
			"repositoryId": {strings.ToLower(r.ID)}, "repositoryType": {"TfsGit"},
			// Newest queued first, so minTime and maxTime cut by queue time.
			"queryOrder": {"queueTimeDescending"}, "minTime": {timeArg(from)}, "maxTime": {timeArg(to)},
			"$top": {strconv.Itoa(pageSize)},
		}
		if branch != "" {
			q.Set("branchName", "refs/heads/"+branch)
		}
		if token != "" {
			q.Set("continuationToken", token)
		}
		var list struct {
			Value []buildJSON `json:"value"`
		}
		h, err := a.call(ctx, http.MethodGet, u, q, nil, &list)
		if err != nil {
			return nil, fail(err)
		}
		for _, b := range list.Value {
			if b.ID <= 0 {
				return nil, errAnswer
			}
			queued := ts(b.QueueTime)
			if queued.IsZero() {
				return nil, errAnswer
			}
			if queued.Before(from) || !queued.Before(to) || (branch != "" && branchName(b.SourceBranch) != branch) {
				continue
			}
			run := a.run(b)
			run.Created = queued
			out = append(out, run)
		}
		if token = h.Get(continuationHeader); token == "" {
			return out, nil
		}
	}
	return nil, errTooBig
}
