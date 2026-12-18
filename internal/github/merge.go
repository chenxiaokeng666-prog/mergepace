package github

import (
	"context"
	"fmt"
	"net/http"
)

// MergePull merges pull request number with method ("merge", "squash" or
// "rebase"), only if its head is still sha: GitHub refuses the merge
// (409) when the pull request moved on, so nothing pushed after the
// decision is merged. It needs the app's Contents and Pull requests
// permissions to be "Read and write". It isn't retried.
func (c *Client) MergePull(ctx context.Context, owner, name string, number int, sha, method string) error {
	in := struct {
		SHA    string `json:"sha"`
		Method string `json:"merge_method"`
	}{sha, method}
	return c.send(ctx, http.MethodPut, fmt.Sprintf("%s/pulls/%d/merge", repoPath(owner, name), number), in, nil)
}
