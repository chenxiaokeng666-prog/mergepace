package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// Writes for a signed-in person (#5269; launch design, "A ready-made team"
// › Decisions): when a person presses one of a question's options on
// Today, the answer is posted on the issue as that person, with their own
// GitHub sign-in token, and the question label is removed the same way.
// GitHub lets that token do only what the person may do and what their
// sign-in allows, so it never opens more than the person has; the caller
// has checked their write access fresh before. Nothing falls back to the
// installation's token: an answer Mergepace posted under its own name
// would not be the person's. The token is never logged, kept or put in an
// error.

// ErrNoPersonWrite is AnswerAsPerson's error when it sent nothing: no
// token, a login GitHub can't have, a repository the installation doesn't
// reach (fail closed, as for a person's reads), or the person's own limit
// used up.
var ErrNoPersonWrite = errors.New("github: can't write as this person here")

// ErrLabelLeft is AnswerAsPerson's error when the answer was posted but
// the label couldn't be removed: the person removes it on the issue.
var ErrLabelLeft = errors.New("github: the answer is posted but the label is still on the issue")

// AnswerAsPerson posts body as a comment on issue number of owner/name,
// then removes label from it, both with the token of the signed-in person
// login. An issue that no longer has the label is not an error. A refusal
// of the comment comes back as an *Error (401, 403 or 404: their sign-in
// may not write issues there), with nothing posted; a refusal of the
// label after the comment was posted comes back wrapping ErrLabelLeft.
func (c *Client) AnswerAsPerson(ctx context.Context, owner, name string, number int, body, label, login, token string) error {
	if token == "" || !validName(login) || !validName(owner) || !validName(name) || number <= 0 || strings.TrimSpace(label) == "" {
		return ErrNoPersonWrite
	}
	issue := fmt.Sprintf("%s/issues/%d", repoPath(owner, name), number)
	if err := c.sendAsPerson(ctx, http.MethodPost, issue+"/comments", map[string]string{"body": body}, login, token); err != nil {
		return err
	}
	err := c.sendAsPerson(ctx, http.MethodDelete, issue+"/labels/"+url.PathEscape(label), nil, login, token)
	var e *Error
	if errors.As(err, &e) && e.Status == http.StatusNotFound && strings.Contains(strings.ToLower(e.Body), "label does not exist") {
		return nil // already removed
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrLabelLeft, err)
	}
	return nil
}

// sendAsPerson makes one write on path with the person's token, counted
// and limited under the person's keys as their reads are (getAsPerson).
// Writes aren't retried.
func (c *Client) sendAsPerson(ctx context.Context, method, path string, in any, login, token string) error {
	owner, _, isRepo, err := repoOf(path)
	if !isRepo || err != nil {
		return ErrNoPersonWrite
	}
	// Only a repository the installation reaches too.
	if _, err := c.tokenFor(ctx, path); err != nil {
		return ErrNoPersonWrite
	}
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	key, lkey := personKey(owner, login), personLimitKey(login)
	if err := c.beforePerson(ctx, key, lkey); err != nil {
		return ErrNoPersonWrite
	}
	req, err := c.bareRequest(ctx, method, path, body)
	if err != nil {
		c.uncount(ctx, key)
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	release, err := c.acquireKey(ctx, lkey)
	if err != nil {
		c.uncount(ctx, key)
		return err
	}
	defer release()
	resp, err := c.roundTrip(ctx, callInfo{count: key, limit: lkey, scope: "person", path: path}, req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	c.countEndpoint(key, path, resp)
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		buf, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		if lerr := c.afterPerson(ctx, key, lkey, resp, buf); lerr != nil {
			return lerr
		}
		return &Error{Status: resp.StatusCode, Path: path, Body: strings.TrimSpace(string(buf))}
	}
	_ = c.afterPerson(ctx, key, lkey, resp, nil)
	return nil
}
