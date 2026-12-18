package github

import (
	"context"
	"fmt"
	"net/http"
)

// UpdatePullBranch merges the base branch into pull request number's
// branch (GitHub's "Update branch"), only if its head is still
// expectedHead: GitHub answers 422 when the head moved, or when the merge
// conflicts, and then changes nothing. It needs the app's Contents and
// Pull requests permissions to be "Read and write". It isn't retried.
func (c *Client) UpdatePullBranch(ctx context.Context, owner, name string, number int, expectedHead string) error {
	in := struct {
		Expected string `json:"expected_head_sha"`
	}{expectedHead}
	return c.send(ctx, http.MethodPut, fmt.Sprintf("%s/pulls/%d/update-branch", repoPath(owner, name), number), in, nil)
}
