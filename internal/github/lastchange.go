package github

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"time"
)

// maxMergedPages caps the pages of 100 MergedSince reads.
const maxMergedPages = 10

// MergedSince lists the pull requests merged at or after since, oldest
// merge first, with Closes, PartOf and Fixes read from their descriptions
// (as OpenPulls does; the description itself isn't kept). It reads closed pull
// requests by last update, newest first, and stops at the first one
// updated before since, or after maxMergedPages pages.
func (c *Client) MergedSince(ctx context.Context, owner, name string, since time.Time) ([]PullRequest, error) {
	var out []PullRequest
	seen := map[int]bool{} // the list moves while we page; a PR can show twice
	for page := 1; page <= maxMergedPages; page++ {
		var batch []struct {
			PullRequest
			Body string `json:"body"`
		}
		path := fmt.Sprintf("%s/pulls?state=closed&sort=updated&direction=desc&per_page=100&page=%d", repoPath(owner, name), page)
		if err := c.get(ctx, path, &batch); err != nil {
			return nil, err
		}
		done := len(batch) < 100
		for _, b := range batch {
			p := b.PullRequest
			if p.UpdatedAt.Before(since) {
				done = true
				break
			}
			if seen[p.Number] || p.MergedAt == nil || p.MergedAt.Before(since) {
				continue
			}
			seen[p.Number] = true
			p.Closes = ClosedBy(b.Body)
			p.PartOf = PartOf(b.Body)
			p.Fixes = FixedTasks(b.Body)
			out = append(out, p)
		}
		if done {
			break
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].MergedAt.Before(*out[j].MergedAt) })
	return out, nil
}

// LastChange is when the newest commit on the default branch that changed
// path was made (its committer date), and found false when no commit did
// (GET /repos/{o}/{r}/commits?path=…&per_page=1). Release-notes tasks read
// it to know since when the notes are due.
func (c *Client) LastChange(ctx context.Context, owner, name, path string) (at time.Time, found bool, err error) {
	var commits []struct {
		Commit struct {
			Committer struct {
				Date time.Time `json:"date"`
			} `json:"committer"`
		} `json:"commit"`
	}
	if err := c.get(ctx, repoPath(owner, name)+"/commits?path="+url.QueryEscape(path)+"&per_page=1", &commits); err != nil {
		return time.Time{}, false, err
	}
	if len(commits) == 0 || commits[0].Commit.Committer.Date.IsZero() {
		return time.Time{}, false, nil
	}
	return commits[0].Commit.Committer.Date, true, nil
}
