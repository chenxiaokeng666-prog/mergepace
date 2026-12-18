package github

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"time"
)

// CommitTime gives when commit sha of owner/name was made (its committer's
// date).
func (c *Client) CommitTime(ctx context.Context, owner, name, sha string) (time.Time, error) {
	if !ValidRepo(owner, name) || sha == "" {
		return time.Time{}, fmt.Errorf("github: bad commit %s/%s@%s", owner, name, sha)
	}
	var out struct {
		Commit struct {
			Committer struct {
				Date time.Time `json:"date"`
			} `json:"committer"`
		} `json:"commit"`
	}
	if err := c.get(ctx, repoPath(owner, name)+"/commits/"+url.PathEscape(sha), &out); err != nil {
		return time.Time{}, err
	}
	if out.Commit.Committer.Date.IsZero() {
		return time.Time{}, errors.New("github: the commit has no date")
	}
	return out.Commit.Committer.Date, nil
}
