package github

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// revertEndpoint is the name the call is counted under (HourUse.Endpoints
// shows it as "POST graphql/revertPullRequest"), after the repository.
const revertEndpoint = "/graphql/revertPullRequest"

const revertMutation = `mutation($id: ID!, $title: String, $body: String) {
  revertPullRequest(input: {pullRequestId: $id, title: $title, body: $body}) {
    revertPullRequest { number title headRefName baseRefName }
  }
}`

// ErrNotMerged is RevertPullRequest's error for a pull request that isn't
// merged: there is nothing to undo, and nothing was sent.
var ErrNotMerged = errors.New("github: that pull request isn't merged, so there is nothing to undo")

// RevertPullRequest opens a pull request that reverts merged pull request
// number, with the given title and body, through GitHub's own revert
// (the revertPullRequest mutation): Mergepace writes no code. The new pull
// request comes back with its number, title, branches and repository.
//
// The pull request is read first: one that isn't merged is ErrNotMerged,
// one whose answer lacks its merge time or ID is an error, never a guess.
// It needs the app's Pull requests and Contents permissions to be "Read and
// write". It isn't retried, and goes through the client's limiter and call
// counts under its own endpoint name, like EnqueuePullRequest.
func (c *Client) RevertPullRequest(ctx context.Context, owner, name string, number int, title, body string) (PullRequest, error) {
	if !ValidRepo(owner, name) {
		return PullRequest{}, fmt.Errorf("github: bad repository %q/%q", owner, name)
	}
	if strings.TrimSpace(title) == "" {
		return PullRequest{}, errors.New("github: a revert needs a title; none was given")
	}
	var pr PullRequest
	var read struct {
		NodeID string `json:"node_id"`
		PullRequest
	}
	if err := c.get(ctx, fmt.Sprintf("%s/pulls/%d", repoPath(owner, name), number), &read); err != nil {
		return PullRequest{}, err
	}
	if read.MergedAt == nil || read.MergedAt.IsZero() {
		return PullRequest{}, ErrNotMerged
	}
	if read.NodeID == "" {
		return PullRequest{}, errors.New("github: GitHub didn't say the pull request's ID, so it can't be undone")
	}
	var data struct {
		Revert struct {
			Inner *struct {
				Number int    `json:"number"`
				Title  string `json:"title"`
				Head   string `json:"headRefName"`
				Base   string `json:"baseRefName"`
			} `json:"revertPullRequest"`
		} `json:"revertPullRequest"`
	}
	msg, err := c.graphql(ctx, owner, name, revertEndpoint, revertMutation,
		map[string]any{"id": read.NodeID, "title": title, "body": body}, &data)
	if err != nil {
		return PullRequest{}, err
	}
	if msg != "" {
		return PullRequest{}, errors.New("github: GitHub refused the revert: " + msg)
	}
	in := data.Revert.Inner
	if in == nil || in.Number <= 0 {
		return PullRequest{}, errors.New("github: GitHub didn't say which pull request the revert opened; look at the repository's pull requests")
	}
	pr.Number, pr.Title, pr.State = in.Number, in.Title, "open"
	pr.Head.Ref, pr.BaseRef = in.Head, in.Base
	pr.Base.Repo = &Repo{FullName: owner + "/" + name}
	return pr, nil
}
