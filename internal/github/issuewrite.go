package github

import (
	"context"
	"fmt"
	"net/http"
)

// CommentIssue posts body as a comment on issue (or pull request) number of
// owner/name, as Mergepace. Any refusal comes back as a *Error: a status of
// 403 or 404 means Mergepace may not write there (Issues: write).
func (c *Client) CommentIssue(ctx context.Context, owner, name string, number int, body string) error {
	return c.issueWrite(ctx, http.MethodPost, owner, name, number, "/comments", body, nil)
}

// SetIssueBody replaces the description of issue number of owner/name with
// body, as Mergepace. Its answer isn't read: any error is a real failure
// (a refusal comes back as a *Error), and the caller reads the issue's time
// with IssueText.
func (c *Client) SetIssueBody(ctx context.Context, owner, name string, number int, body string) error {
	return c.issueWrite(ctx, http.MethodPatch, owner, name, number, "", body, nil)
}

// issueWrite sends {"body": body} to issue number's path plus sub, and
// reads the answer into out (nil: not read).
func (c *Client) issueWrite(ctx context.Context, method, owner, name string, number int, sub, body string, out any) error {
	if !ValidRepo(owner, name) || number <= 0 {
		return fmt.Errorf("github: bad issue %s/%s#%d", owner, name, number)
	}
	return c.send(ctx, method, fmt.Sprintf("%s/issues/%d%s", repoPath(owner, name), number, sub), map[string]string{"body": body}, out)
}
