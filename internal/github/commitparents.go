package github

import (
	"context"
	"errors"
	"net/url"
)

// CommitParents reads a commit's parents, the first parent first (GET
// /repos/{o}/{r}/git/commits/{sha}: the commit object alone, no files).
// For a full SHA the answer never changes. A commit GitHub answers for
// without its SHA, or with a parent left blank, is an error: never a
// guess.
func (c *Client) CommitParents(ctx context.Context, owner, name, sha string) ([]string, error) {
	var b struct {
		SHA     string `json:"sha"`
		Parents []struct {
			SHA string `json:"sha"`
		} `json:"parents"`
	}
	if err := c.get(ctx, repoPath(owner, name)+"/git/commits/"+url.PathEscape(sha), &b); err != nil {
		return nil, err
	}
	if b.SHA == "" {
		return nil, errors.New("GitHub answered for a commit without saying which: try again later")
	}
	out := make([]string, 0, len(b.Parents))
	for _, p := range b.Parents {
		if p.SHA == "" {
			return nil, errors.New("GitHub left a parent of commit " + b.SHA + " blank: try again later")
		}
		out = append(out, p.SHA)
	}
	return out, nil
}
