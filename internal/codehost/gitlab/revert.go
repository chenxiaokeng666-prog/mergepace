package gitlab

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/mergepace/mergepace/internal/codehost"
	"github.com/mergepace/mergepace/internal/integration"
)

// This file is "Undo this merge" on GitLab: the host's own revert of a merged
// merge request, opened as a new merge request. GitLab writes the code (its
// commit revert); Mergepace writes none.

var _ codehost.Reverter = (*Adapter)(nil)

// revertSource is the part of a merge request RevertChange reads: the commit
// the merge made, a merge commit or, for a squash, the squashed commit.
type revertSource struct {
	State          string `json:"state"`
	TargetBranch   string `json:"target_branch"`
	MergeCommitSHA string `json:"merge_commit_sha"`
	SquashSHA      string `json:"squash_commit_sha"`
}

// RevertChange opens a merge request that reverts merged merge request number
// of repoID (a numeric project ID), with the given title and body. It makes
// the branch revert-<number> from the target branch, has GitLab revert the
// merge (or squash) commit onto it, then opens the merge request against the
// target branch. A merge request that isn't merged, or that left no single
// commit to revert (a fast-forward merge), is an error in plain words, never
// a guess. Each call is sent once, and nothing is made after a call that
// failed.
func (a *Adapter) RevertChange(ctx context.Context, repoID string, number int, title, body string) (codehost.Change, error) {
	if !numeric(repoID) || number <= 0 {
		return codehost.Change{}, codehost.ErrNotFound
	}
	ref := a.Info().Nouns.ChangeRef(number)
	project := "/projects/" + repoID
	var src revertSource
	if err := a.call(ctx, http.MethodGet, project+"/merge_requests/"+strconv.Itoa(number), nil, &src); err != nil {
		return codehost.Change{}, fail(err)
	}
	if src.State != "merged" {
		return codehost.Change{}, fmt.Errorf("Mergepace can't undo %s: it isn't merged on GitLab. Merge it first, or close it", ref)
	}
	commit := src.MergeCommitSHA
	if commit == "" {
		commit = src.SquashSHA
	}
	if !fullSHA(commit) || src.TargetBranch == "" {
		return codehost.Change{}, fmt.Errorf("Mergepace can't undo %s: GitLab didn't give one commit for its merge (a fast-forward merge leaves none). Revert it on GitLab by hand", ref)
	}

	branch := "revert-" + strconv.Itoa(number)
	err := a.call(ctx, http.MethodPost, project+"/repository/branches?branch="+url.QueryEscape(branch)+"&ref="+url.QueryEscape(src.TargetBranch), nil, nil)
	if err != nil {
		return codehost.Change{}, revertFailed(ref, branch, "make the branch", err)
	}
	err = a.call(ctx, http.MethodPost, project+"/repository/commits/"+commit+"/revert", map[string]string{"branch": branch}, nil)
	if err != nil {
		// Leave no empty branch behind, so trying again isn't blocked by it.
		_ = a.call(ctx, http.MethodDelete, project+"/repository/branches/"+url.PathEscape(branch), nil, nil)
		return codehost.Change{}, revertFailed(ref, branch, "revert it", err)
	}
	var made mergeRequest
	err = a.call(ctx, http.MethodPost, project+"/merge_requests", map[string]string{
		"source_branch": branch, "target_branch": src.TargetBranch, "title": title, "description": body,
	}, &made)
	if err != nil {
		return codehost.Change{}, revertFailed(ref, branch, "open the merge request for it", err)
	}
	return made.change(a), nil
}

// revertFailed says why one step of an undo failed and what to do next.
// GitLab's own message is outside text, so only the status counts.
func revertFailed(ref, branch, step string, err error) error {
	if errors.Is(err, errToken) {
		return err
	}
	var e *integration.Error
	if !errors.As(err, &e) {
		return err
	}
	switch e.Status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("GitLab didn't let Mergepace %s to undo %s: the connection needs the api scope and the right to push branches and open merge requests; connect the group again with them", step, ref)
	case http.StatusNotFound:
		return codehost.ErrNotFound
	case http.StatusBadRequest, http.StatusConflict, http.StatusUnprocessableEntity:
		return fmt.Errorf("GitLab wouldn't %s to undo %s. If the branch %s already exists, delete it on GitLab or undo it there by hand; a later change to the same lines also stops a revert", step, ref, branch)
	}
	return err
}
