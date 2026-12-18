package githubhost

import (
	"context"
	"errors"

	"github.com/mergepace/mergepace/internal/codehost"
	"github.com/mergepace/mergepace/internal/github"
)

// The branch calls of a merge train (CapTrain): GitHub's refs, merges and
// commit objects, with the App's Contents: write, as for branch updates.

// CreateBranch makes branch at commit sha; an error when it exists.
func (a *Adapter) CreateBranch(ctx context.Context, repoID, branch, sha string) error {
	owner, name, err := a.known(repoID)
	if err != nil {
		return err
	}
	return fail(a.api.CreateBranch(ctx, owner, name, branch, sha))
}

// MergeInto merges commit head into branch and returns the branch's new
// head; codehost.ErrConflict when they conflict.
func (a *Adapter) MergeInto(ctx context.Context, repoID, branch, head string) (string, error) {
	owner, name, err := a.known(repoID)
	if err != nil {
		return "", err
	}
	sha, err := a.api.MergeIntoBranch(ctx, owner, name, branch, head, "Merge "+head+" into "+branch)
	if errors.Is(err, github.ErrMergeConflict) {
		return "", codehost.ErrConflict
	}
	return sha, fail(err)
}

// SameTree says whether commits a and b hold the same tree.
func (a *Adapter) SameTree(ctx context.Context, repoID, x, y string) (bool, error) {
	owner, name, err := a.known(repoID)
	if err != nil {
		return false, err
	}
	tx, err := a.api.CommitTree(ctx, owner, name, x)
	if err != nil {
		return false, fail(err)
	}
	ty, err := a.api.CommitTree(ctx, owner, name, y)
	if err != nil {
		return false, fail(err)
	}
	return tx == ty, nil
}

// DeleteBranch deletes branch; one already gone is no error.
func (a *Adapter) DeleteBranch(ctx context.Context, repoID, branch string) error {
	owner, name, err := a.known(repoID)
	if err != nil {
		return err
	}
	return fail(a.api.DeleteBranch(ctx, owner, name, branch))
}
