package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

// ReviewsRequired says whether changes reach branch of owner/name only
// after at least one approving review: a ruleset in force on the branch
// with a pull request rule that asks for one (read first: rulesets need no
// Administration permission), or else classic branch protection's required
// reviews. A git reference's pin moves on its own on a push to such a
// branch, since the repository's own reviews decided the change
// (docs/design/projects, "Who moves a pin").
//
// Anything not read counts as not required (false, with the error): the
// new version is then held for a person to accept, never served unasked.
// A branch with no classic protection (GitHub's 404) is simply not
// protected (false, nil); so is a plan without rulesets.
func (c *Client) ReviewsRequired(ctx context.Context, owner, name, branch string) (bool, error) {
	b := url.PathEscape(branch)
	for page := 1; ; page++ {
		var rules []struct {
			Type       string `json:"type"`
			Parameters struct {
				Approvals int `json:"required_approving_review_count"`
			} `json:"parameters"`
		}
		err := c.get(ctx, fmt.Sprintf("%s/rules/branches/%s?per_page=100&page=%d", repoPath(owner, name), b, page), &rules)
		if err != nil {
			if page == 1 && errors.Is(planErr(err), ErrPlan) {
				break // no rulesets on this plan: classic protection alone
			}
			return false, err
		}
		for _, r := range rules {
			if r.Type == "pull_request" && r.Parameters.Approvals >= 1 {
				return true, nil
			}
		}
		if len(rules) < 100 {
			break
		}
		if page == requiredRulePages {
			return false, errRequiredUnknown
		}
	}
	var reviews struct {
		Approvals int `json:"required_approving_review_count"`
	}
	err := c.get(ctx, repoPath(owner, name)+"/branches/"+b+"/protection/required_pull_request_reviews", &reviews)
	var ge *Error
	switch {
	case errors.As(err, &ge) && ge.Status == http.StatusNotFound:
		return false, nil // not protected, or no reviews required
	case err != nil:
		return false, err
	}
	return reviews.Approvals >= 1, nil
}
