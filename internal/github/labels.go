package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// CreateLabel adds a label to owner/name, with color (six hex digits, no
// "#") and description. A label that already exists is not an error. Any
// other refusal comes back as a *Error: a status of 403 or 404 means
// Mergepace may not manage labels there; anything else is worth trying again.
func (c *Client) CreateLabel(ctx context.Context, owner, name, label, color, description string) error {
	body := map[string]string{"name": label}
	if color != "" {
		body["color"] = strings.TrimPrefix(color, "#")
	}
	if description != "" {
		body["description"] = description
	}
	err := c.send(ctx, http.MethodPost, repoPath(owner, name)+"/labels", body, nil)
	var ge *Error
	if errors.As(err, &ge) && ge.Status == http.StatusUnprocessableEntity && strings.Contains(ge.Body, "already_exists") {
		return nil
	}
	return err
}

// maxLabelPages bounds ListLabels: 1,000 labels is more than a picker shows.
const maxLabelPages = 10

// ListLabels lists the names of owner/name's labels, in the order GitHub
// gives them (by name), at most 1,000. Paging uses the page parameter.
func (c *Client) ListLabels(ctx context.Context, owner, name string) ([]string, error) {
	var out []string
	for page := 1; page <= maxLabelPages; page++ {
		var batch []Label
		path := fmt.Sprintf("%s/labels?per_page=100&page=%d", repoPath(owner, name), page)
		if err := c.get(ctx, path, &batch); err != nil {
			return nil, err
		}
		for _, l := range batch {
			out = append(out, l.Name)
		}
		if len(batch) < 100 {
			break
		}
	}
	return out, nil
}

// labelPath is the API path of owner/name's label.
func labelPath(owner, name, label string) string {
	return repoPath(owner, name) + "/labels/" + url.PathEscape(label)
}

// GetLabel reads owner/name's label: its description, and found false
// (with no error) when there is no such label.
func (c *Client) GetLabel(ctx context.Context, owner, name, label string) (description string, found bool, err error) {
	var l Label
	err = c.get(ctx, labelPath(owner, name, label), &l)
	var ge *Error
	if errors.As(err, &ge) && ge.Status == http.StatusNotFound {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return l.Description, true, nil
}

// LabelInUse reports whether an open issue or pull request of owner/name
// carries label (one read of at most one item).
func (c *Client) LabelInUse(ctx context.Context, owner, name, label string) (bool, error) {
	q := url.Values{"labels": {label}, "state": {"open"}, "per_page": {"1"}}
	var items []struct {
		Number int `json:"number"`
	}
	if err := c.get(ctx, repoPath(owner, name)+"/issues?"+q.Encode(), &items); err != nil {
		return false, err
	}
	return len(items) > 0, nil
}

// DeleteLabel removes owner/name's label, from every issue and pull request
// that carries it too. A label that is already gone is not an error. Any
// other refusal comes back as a *Error, as for CreateLabel.
func (c *Client) DeleteLabel(ctx context.Context, owner, name, label string) error {
	err := c.send(ctx, http.MethodDelete, labelPath(owner, name, label), nil, nil)
	var ge *Error
	if errors.As(err, &ge) && ge.Status == http.StatusNotFound {
		return nil
	}
	return err
}

// AddIssueLabel adds label to issue number of owner/name (it must already
// exist; adding one the issue has is not an error). Any refusal comes back
// as a *Error: a status of 403 or 404 means Mergepace may not manage labels
// there (Issues: write); anything else is worth trying again.
func (c *Client) AddIssueLabel(ctx context.Context, owner, name string, number int, label string) error {
	body := map[string][]string{"labels": {label}}
	return c.send(ctx, http.MethodPost, fmt.Sprintf("%s/issues/%d/labels", repoPath(owner, name), number), body, nil)
}

// RemoveIssueLabel removes label from issue number of owner/name (an issue
// that doesn't have it is not an error). Any refusal comes back as a
// *Error: a status of 403 or 404 means Mergepace may not manage labels
// there (Issues: write).
func (c *Client) RemoveIssueLabel(ctx context.Context, owner, name string, number int, label string) error {
	err := c.send(ctx, http.MethodDelete, fmt.Sprintf("%s/issues/%d/labels/%s", repoPath(owner, name), number, url.PathEscape(label)), nil, nil)
	var e *Error
	if errors.As(err, &e) && e.Status == http.StatusNotFound && strings.Contains(strings.ToLower(e.Body), "label does not exist") {
		return nil
	}
	return err
}
