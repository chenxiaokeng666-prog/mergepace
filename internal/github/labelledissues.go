package github

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"time"
)

// maxLabelledSincePages is how many pages of 100 issues LabelledSince
// reads at most.
const maxLabelledSincePages = 3

// ErrTooManyLabelled is LabelledSince's error when more issues changed
// than it reads: some may be missing, so it gives no list rather than a
// part of one.
var ErrTooManyLabelled = errors.New("more than 300 issues with this label changed in that time, so Mergepace can't read them all")

// LabelledSince lists the issues and pull requests of owner/name carrying
// label, in any state (open or closed), that changed at or after since,
// newest change first, at most 300 (pull requests have PullRequest set).
// It is how a read finds ideas the planner already closed. A read that
// fails, or finds more than it reads, fails as a whole.
func (c *Client) LabelledSince(ctx context.Context, owner, name, label string, since time.Time) ([]Issue, error) {
	var out []Issue
	for page := 1; page <= maxLabelledSincePages; page++ {
		var batch []Issue
		path := repoPath(owner, name) + fmt.Sprintf("/issues?state=all&labels=%s&since=%s&sort=updated&direction=desc&per_page=100&page=%d",
			url.QueryEscape(label), url.QueryEscape(since.UTC().Format(time.RFC3339)), page)
		if err := c.get(ctx, path, &batch); err != nil {
			return nil, err
		}
		out = append(out, batch...)
		if len(batch) < 100 {
			return out, nil
		}
	}
	return nil, ErrTooManyLabelled
}
