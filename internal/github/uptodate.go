package github

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

// RequiresUpToDate says whether the branch makes pull requests be up to date
// with it before they merge ("Require branches to be up to date"): the
// launch design's merge ceiling ("From 1 agent to 1,000 or more", part 1) is
// only a hard limit then. It reads the branch protection and the rules in
// force on the branch (rulesets, readable without the Administration
// permission). known is false when it can't be told (neither can say yes and
// one of them can't be read): callers keep today's behaviour. A plan that
// offers neither (GitHub's "Upgrade to GitHub Pro" refusal) is a known no.
func (c *Client) RequiresUpToDate(ctx context.Context, owner, name, branch string) (required, known bool, err error) {
	var rule struct {
		Strict bool `json:"strict"`
	}
	b := url.PathEscape(branch)
	err = c.get(ctx, repoPath(owner, name)+"/branches/"+b+"/protection/required_status_checks", &rule)
	var ge *Error
	classicKnown := false
	switch {
	case err == nil:
		if rule.Strict {
			return true, true, nil
		}
		classicKnown = true
	case errors.As(err, &ge) && ge.Status == http.StatusNotFound &&
		(strings.Contains(strings.ToLower(ge.Body), "not protected") || strings.Contains(strings.ToLower(ge.Body), "required status checks not enabled")):
		classicKnown, err = true, nil
	case errors.Is(planErr(err), ErrPlan):
		// The plan offers no branch protection (a private repository on
		// GitHub Free answers "Upgrade to GitHub Pro…"), so nothing can
		// require branches up to date through it.
		classicKnown, err = true, nil
	}
	classicErr := err
	var rules []struct {
		Type       string `json:"type"`
		Parameters struct {
			Strict bool `json:"strict_required_status_checks_policy"`
		} `json:"parameters"`
	}
	if rerr := c.get(ctx, repoPath(owner, name)+"/rules/branches/"+b, &rules); rerr != nil {
		if errors.Is(planErr(rerr), ErrPlan) && classicKnown {
			// No rulesets on this plan either: none can require it.
			return false, true, nil
		}
		if classicErr == nil {
			classicErr = rerr
		}
		return false, false, classicErr
	}
	for _, r := range rules {
		if r.Type == "required_status_checks" && r.Parameters.Strict {
			return true, true, nil
		}
	}
	if !classicKnown {
		return false, false, classicErr
	}
	return false, true, nil
}
