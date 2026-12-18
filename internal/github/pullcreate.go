package github

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// OpenedPull is a pull request Mergepace opened or found for one of its
// changes (#2993): its number and its page on GitHub.
type OpenedPull struct {
	Number int    `json:"number"`
	URL    string `json:"html_url"`
}

// headPull is what pull request lists say about one pull request's head.
type headPull struct {
	OpenedPull
	MergedAt *time.Time `json:"merged_at"`
	Head     struct {
		Ref  string `json:"ref"`
		Repo *struct {
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"head"`
}

// fromBranch reports whether p's head is branch in owner/name itself (not
// a fork's branch of the same name).
func (p headPull) fromBranch(owner, name, branch string) bool {
	return p.Head.Ref == branch && p.Head.Repo != nil && strings.EqualFold(p.Head.Repo.FullName, owner+"/"+name)
}

// pullsFrom is the list of owner/name's pull requests in state from
// branch, newest first.
func (c *Client) pullsFrom(ctx context.Context, owner, name, branch, state string) ([]headPull, error) {
	var out []headPull
	path := fmt.Sprintf("%s/pulls?state=%s&head=%s&sort=created&direction=desc&per_page=10",
		repoPath(owner, name), state, url.QueryEscape(owner+":"+branch))
	if err := c.get(ctx, path, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// OpenPullFrom finds the open pull request from branch in owner/name
// itself; found is false when there is none.
func (c *Client) OpenPullFrom(ctx context.Context, owner, name, branch string) (OpenedPull, bool, error) {
	list, err := c.pullsFrom(ctx, owner, name, branch, "open")
	if err != nil {
		return OpenedPull{}, false, err
	}
	for _, p := range list {
		if p.fromBranch(owner, name, branch) {
			return p.OpenedPull, true, nil
		}
	}
	return OpenedPull{}, false, nil
}

// LastMergedFrom gives when the newest merged pull request from branch in
// owner/name itself was merged; found is false when none was.
func (c *Client) LastMergedFrom(ctx context.Context, owner, name, branch string) (time.Time, bool, error) {
	list, err := c.pullsFrom(ctx, owner, name, branch, "closed")
	if err != nil {
		return time.Time{}, false, err
	}
	var last time.Time
	for _, p := range list {
		if p.fromBranch(owner, name, branch) && p.MergedAt != nil && p.MergedAt.After(last) {
			last = *p.MergedAt
		}
	}
	return last, !last.IsZero(), nil
}

// CreatePull opens a pull request from branch into base, with title and
// body. A refusal comes back as a *Error: 403 or 404 when Mergepace may not
// open pull requests there, 422 when one from branch is already open (or
// branch has nothing new).
func (c *Client) CreatePull(ctx context.Context, owner, name, branch, base, title, body string) (OpenedPull, error) {
	in := map[string]string{"title": title, "head": branch, "base": base, "body": body}
	var out OpenedPull
	if err := c.send(ctx, http.MethodPost, repoPath(owner, name)+"/pulls", in, &out); err != nil {
		return OpenedPull{}, err
	}
	if out.Number <= 0 {
		return OpenedPull{}, fmt.Errorf("github: opening a pull request in %s/%s gave no number", owner, name)
	}
	return out, nil
}
