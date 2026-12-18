package github

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ErrNotIssue is IssueText's error for a number that is a pull request,
// not an issue: it has no task text.
var ErrNotIssue = errors.New("github: that number is a pull request, not an issue")

// IssueText reads one issue's text (its body) as it is now, with the time
// it last changed (its updated_at, the git host's clock; zero when the
// answer has none): the task's "why" page shows the text and Accept
// approves it with that time (#5320, #5503). The read is asked
// with If-None-Match, so an unchanged issue costs no rate limit. A pull
// request is ErrNotIssue, and an issue moved to another repository is an
// error, never another repository's text. A 404 or 410 satisfies
// errors.Is(err, ErrNotFound).
func (c *Client) IssueText(ctx context.Context, owner, name string, number int) (string, time.Time, error) {
	if !ValidRepo(owner, name) {
		return "", time.Time{}, fmt.Errorf("github: bad repository %q/%q", owner, name)
	}
	if number <= 0 {
		return "", time.Time{}, fmt.Errorf("github: bad issue number %d", number)
	}
	var out struct {
		Number        int       `json:"number"`
		Body          *string   `json:"body"`
		UpdatedAt     time.Time `json:"updated_at"`
		RepositoryURL string    `json:"repository_url"`
		PullRequest   *struct{} `json:"pull_request"`
	}
	path := repoPath(owner, name) + "/issues/" + strconv.Itoa(number)
	if err := c.get(ctx, path, &out); err != nil {
		return "", time.Time{}, err
	}
	if out.Number != number || (out.RepositoryURL != "" &&
		!strings.HasSuffix(strings.ToLower(out.RepositoryURL), strings.ToLower(repoPath(owner, name)))) {
		return "", time.Time{}, fmt.Errorf("github: %s: the issue was moved to another repository", path)
	}
	if out.PullRequest != nil {
		return "", time.Time{}, ErrNotIssue
	}
	if out.Body == nil {
		return "", out.UpdatedAt, nil // an issue with no text: GitHub sends null
	}
	return *out.Body, out.UpdatedAt, nil
}
