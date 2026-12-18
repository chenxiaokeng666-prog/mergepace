// Package cigate is the first step of a CI pipeline: it waits a moment after
// a push and lets heavy jobs run only if no newer commit has arrived on the
// branch since. Bursts of agent pushes (and of merges to main) then cost one
// full CI run instead of several that get cancelled halfway.
package cigate

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mergepace/mergepace/internal/codehost"
)

// Source reads a branch's current commit and whether a commit has runs of a
// workflow. A branch the code host doesn't have, or can't show (e.g. one in
// a fork), comes back from BranchHead as an error wrapping
// codehost.ErrNotFound.
type Source interface {
	BranchHead(ctx context.Context, owner, name, branch string) (string, error)
	RunsForCommit(ctx context.Context, owner, name string, workflowID int64, sha string) (int, error)
}

// Input describes the run being gated.
type Input struct {
	Repo   string // owner/name
	Branch string
	SHA    string
	Settle time.Duration
	// WorkflowID is the CI workflow running this gate. When set,
	// a run is skipped only if the newer commit has a run of this same
	// workflow. Other CI systems leave it 0, and the check is not made.
	WorkflowID int64
}

// Decision says whether the heavy jobs should run.
type Decision struct {
	Run    bool
	Reason string
	Head   string
}

// Sleep waits for d or until ctx ends. Tests replace it.
var Sleep = func(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Decide waits in.Settle, then compares the branch head with in.SHA.
// When in doubt (branch unreadable, e.g. a fork), it lets the run go ahead.
func Decide(ctx context.Context, src Source, in Input) (Decision, error) {
	owner, name, ok := strings.Cut(in.Repo, "/")
	if !ok || in.Branch == "" || in.SHA == "" {
		return Decision{}, errors.New("need the repository (owner/name), the branch and the commit SHA")
	}
	if in.Settle > 0 {
		if err := Sleep(ctx, in.Settle); err != nil {
			return Decision{}, err
		}
	}
	head, err := src.BranchHead(ctx, owner, name, in.Branch)
	if err != nil {
		if errors.Is(err, codehost.ErrNotFound) {
			return Decision{Run: true, Reason: fmt.Sprintf("Can't see branch %s here (a fork?), so running as usual.", in.Branch)}, nil
		}
		return Decision{Run: true, Reason: "Couldn't read the branch, so running as usual: " + err.Error()}, nil
	}
	if !strings.EqualFold(head, in.SHA) {
		// Skip only if the newer commit really has a run of this workflow.
		// It may have none: "[skip ci]" or paths-ignore.
		if in.WorkflowID > 0 {
			n, err := src.RunsForCommit(ctx, owner, name, in.WorkflowID, head)
			if err != nil || n == 0 {
				return Decision{Run: true, Head: head, Reason: fmt.Sprintf("A newer commit (%s) is on %s but has no run of this workflow, so running as usual.", short(head), in.Branch)}, nil
			}
		}
		return Decision{Run: false, Head: head, Reason: fmt.Sprintf("A newer commit (%s) is already on %s; its run covers this one.", short(head), in.Branch)}, nil
	}
	return Decision{Run: true, Head: head, Reason: fmt.Sprintf("%s is still the newest commit on %s.", short(in.SHA), in.Branch)}, nil
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
