package azuredevops

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/mergepace/mergepace/internal/codehost"
	"github.com/mergepace/mergepace/internal/integration"
)

var _ codehost.Reverter = (*Adapter)(nil)

// How long RevertChange waits for Azure DevOps to write the revert: at most
// revertReads reads, revertWait apart (the first read comes at once).
const (
	revertReads = 4
	revertWait  = 2 * time.Second
)

// What RevertChange says when it can't undo a merge, in plain words that
// say what to do. None holds Azure DevOps's own message.
var (
	errNotMerged   = errors.New("this pull request isn't completed, so there is nothing to undo: Undo this merge works on a completed pull request")
	errRevertNoGo  = errors.New("Mergepace's Azure DevOps connection may not undo this merge: give its account Contribute and Create branch in this repository, or revert it by hand on Azure DevOps")
	errRevertExist = errors.New("Azure DevOps already has a branch for undoing this pull request (revert-<number>): open or delete that branch on Azure DevOps, then try again")
	errRevertFail  = errors.New("Azure DevOps couldn't write the undo: it may conflict with newer changes, or a branch policy stopped it. Open the pull request on Azure DevOps and revert it there")
	errRevertSlow  = errors.New("Azure DevOps is still writing the undo: look for the branch revert-<number> on Azure DevOps in a minute, or try again")
)

// revertJSON is Azure DevOps's answer to a revert request and to a read of
// it: its ID and how it stands.
type revertJSON struct {
	ID     int    `json:"revertId"`
	Status string `json:"status"`
}

// RevertChange undoes completed pull request number through Azure DevOps's
// own reverts API: the host writes the revert from the pull request onto
// its target branch, into a new branch revert-<number>, and Mergepace then
// opens a pull request from that branch with title and body. Mergepace
// writes no code. The revert is asked for once (a lost answer is an error,
// never a second branch); its progress is read at most revertReads times.
func (a *Adapter) RevertChange(ctx context.Context, repoID string, number int, title, body string) (codehost.Change, error) {
	base, err := a.repoURL(repoID)
	if err != nil {
		return codehost.Change{}, err
	}
	if number <= 0 {
		return codehost.Change{}, codehost.ErrNotFound
	}
	// Only a completed pull request is undone: never a guess.
	var pr prJSON
	if err := a.get(ctx, base+"/pullRequests/"+strconv.Itoa(number), nil, &pr); err != nil {
		return codehost.Change{}, fail(err)
	}
	c, err := a.change(pr, repoID)
	if err != nil || pr.ID != number {
		return codehost.Change{}, errAnswer
	}
	if c.State != codehost.ChangeMerged {
		return codehost.Change{}, errNotMerged
	}
	if c.Base == "" {
		return codehost.Change{}, errAnswer
	}
	branch := "revert-" + strconv.Itoa(number)
	var rv revertJSON
	resp, err := a.send(ctx, http.MethodPost, base+"/reverts", nil, false, map[string]any{
		"generatedRefName": "refs/heads/" + branch,
		"ontoRefName":      "refs/heads/" + c.Base,
		"source":           map[string]any{"pullRequestId": number},
	}, &rv)
	if err != nil {
		return codehost.Change{}, revertRefused(resp, err)
	}
	if rv.ID <= 0 {
		return codehost.Change{}, errAnswer
	}
	for i := 0; ; i++ {
		switch strings.ToLower(rv.Status) {
		case "completed":
			return a.openRevertChange(ctx, repoID, base, branch, c.Base, title, body)
		case "queued", "inprogress", "notset", "":
		default: // failed, conflicts, rejectedByPolicy, abandoned, anything new
			return codehost.Change{}, errRevertFail
		}
		if i >= revertReads {
			return codehost.Change{}, errRevertSlow
		}
		if i > 0 {
			if err := a.sleep(ctx, revertWait); err != nil {
				return codehost.Change{}, err
			}
		}
		var cur revertJSON
		if err := a.get(ctx, base+"/reverts/"+strconv.Itoa(rv.ID), nil, &cur); err != nil {
			return codehost.Change{}, fail(err)
		}
		if cur.ID != rv.ID {
			return codehost.Change{}, errAnswer
		}
		rv = cur
	}
}

// openRevertChange opens the pull request from the revert's branch into the
// branch the merge went to.
func (a *Adapter) openRevertChange(ctx context.Context, repoID, base, branch, target, title, body string) (codehost.Change, error) {
	var out prJSON
	resp, err := a.send(ctx, http.MethodPost, base+"/pullRequests", nil, false, map[string]any{
		"sourceRefName": "refs/heads/" + branch,
		"targetRefName": "refs/heads/" + target,
		"title":         title,
		"description":   body,
	}, &out)
	if err != nil {
		return codehost.Change{}, revertRefused(resp, err)
	}
	c, err := a.change(out, repoID)
	if err != nil {
		return codehost.Change{}, err
	}
	return c, nil
}

// revertRefused maps a refused revert or pull request by its status and
// Azure DevOps's error type; anything it doesn't know stays an error.
func revertRefused(resp *integration.Response, err error) error {
	var e *integration.Error
	if !errors.As(err, &e) {
		return err
	}
	kind := ""
	if resp != nil {
		var body errorJSON
		if json.Unmarshal(resp.Body, &body) == nil {
			kind = strings.ToLower(body.TypeKey)
		}
	}
	switch {
	case strings.Contains(kind, "alreadyexist") || e.Status == http.StatusConflict:
		return errRevertExist
	case e.Status == http.StatusForbidden || e.Status == http.StatusUnauthorized:
		return errRevertNoGo
	case e.Status == http.StatusBadRequest:
		return errRevertFail
	}
	return err
}
