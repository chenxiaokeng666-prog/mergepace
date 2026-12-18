// Package githubqueue is the GitHub kind of the merge-queue area: it adds
// pull requests to GitHub's merge queue with their exact head.
package githubqueue

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/integration"
	"github.com/mergepace/mergepace/internal/mergequeue"
)

// GitHubName is the GitHub kind's registered name.
const GitHubName = "github_merge_queue"

// Enqueuer is the GitHub call the kind makes (*github.Client): tests give
// a fake.
type Enqueuer interface {
	EnqueuePullRequest(ctx context.Context, owner, name string, number int, headSHA string) error
}

// GitHub adds pull requests to GitHub's merge queue.
type GitHub struct {
	// Host makes the call (the GitHub client, which keeps the rate limit
	// and the call counts).
	Host Enqueuer
	// Target names the host in Health, e.g. its address.
	Target string
	// Record notes how the host answers; nil records nothing.
	Record *integration.Health
	// Now is the clock; time.Now when nil.
	Now func() time.Time
}

var _ mergequeue.Queue = (*GitHub)(nil)

// Name returns "github_merge_queue".
func (*GitHub) Name() string { return GitHubName }

// Spec describes the kind. It has no options: it uses the repository's
// own GitHub connection.
func (*GitHub) Spec() integration.Spec {
	return integration.Spec{
		Name: GitHubName, Title: "GitHub merge queue", Area: mergequeue.Area,
		Docs: "docs/merge-queue.md",
	}
}

// Event is "merge_group", the event GitHub's merge queue sends.
func (*GitHub) Event() string { return "merge_group" }

// CIExample is how a GitHub Actions workflow runs on the queue's event.
func (*GitHub) CIExample() string { return "on: [pull_request, merge_group]" }

func (g *GitHub) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

// wait is the plain error for a host that keeps failing and is being left
// alone until retry.
func (g *GitHub) wait() error {
	st := g.Record.Get(GitHubName, g.Target)
	if st.State == integration.Unavailable && g.now().Before(st.RetryAt) {
		return fmt.Errorf("GitHub isn't answering (%s); the merge queue is tried again in %s", st.Reason, integration.InWords(st.RetryAt.Sub(g.now())))
	}
	return nil
}

// Enqueue adds the pull request to the queue with its exact head
// (github.Client.EnqueuePullRequest).
func (g *GitHub) Enqueue(ctx context.Context, repo string, number int, headSHA string) error {
	owner, name, ok := strings.Cut(repo, "/")
	if !ok {
		return fmt.Errorf("mergequeue: %q isn't a repository written owner/name", repo)
	}
	if err := g.wait(); err != nil {
		return err
	}
	at := g.now()
	err := g.Host.EnqueuePullRequest(ctx, owner, name, number, headSHA)
	g.note(at, err)
	return plain(err)
}

// plain is err without what GitHub's answer said (its body can echo what
// was sent): the status in plain words instead.
func plain(err error) error {
	var he *github.Error
	if errors.As(err, &he) {
		switch he.Status {
		case 403:
			return fmt.Errorf("GitHub didn't allow adding to the merge queue (answered 403): give Mergepace's GitHub App write access to pull requests, and turn on the merge queue for the branch")
		case 404:
			return fmt.Errorf("GitHub couldn't find the pull request or its merge queue (answered 404): check the branch has a merge queue")
		}
		return fmt.Errorf("GitHub answered %d when adding to the merge queue", he.Status)
	}
	return err
}

// note records the call in Health: an answer GitHub gave on purpose
// (refused, the head moved, a limit) is the host working; no answer or a
// 5xx is a failure.
func (g *GitHub) note(at time.Time, err error) {
	took := g.now().Sub(at)
	reason := ""
	var he *github.Error
	switch {
	case err == nil, errors.Is(err, github.ErrHeadMoved):
	case errors.As(err, &he):
		if he.Status >= 500 {
			reason = fmt.Sprintf("answered %d", he.Status)
		}
	case isLimit(err):
	case errors.Is(err, context.DeadlineExceeded):
		reason = "no answer in time"
	default:
		reason = "no answer"
	}
	g.Record.Record(GitHubName, g.Target, at, took, reason)
}

func isLimit(err error) bool {
	var rl *github.RateLimitError
	var bud *github.BudgetError
	return errors.As(err, &rl) || errors.As(err, &bud)
}

// Health says whether GitHub answered the last call: nil until one failed.
func (g *GitHub) Health(context.Context) error { return g.wait() }

// Delivery reads GitHub's merge queue deliveries: merge_group
// checks_requested asks for checks on the commit the queue tests, and
// pull_request dequeued takes a pull request out.
func (*GitHub) Delivery(event, action string) mergequeue.Delivery {
	switch {
	case event == "merge_group" && action == "checks_requested":
		return mergequeue.ChecksRequested
	case event == "pull_request" && action == "dequeued":
		return mergequeue.Dequeued
	}
	return mergequeue.NotQueue
}

// queueBranchPrefix starts the branches GitHub's merge queue tests on.
const queueBranchPrefix = "gh-readonly-queue/"

// QueuedPull reads GitHub's queue branch,
// gh-readonly-queue/<base>/pr-<number>-<head>.
func (*GitHub) QueuedPull(branch string) (pr int, head string, ok bool) {
	branch = strings.TrimPrefix(branch, "refs/heads/")
	if !strings.HasPrefix(branch, queueBranchPrefix) {
		return 0, "", false
	}
	last := branch[strings.LastIndex(branch, "/")+1:]
	rest, found := strings.CutPrefix(last, "pr-")
	if !found {
		return 0, "", false
	}
	num, head, found := strings.Cut(rest, "-")
	n, err := strconv.Atoi(num)
	if !found || err != nil || n <= 0 || !mergequeue.FullSHA(head) {
		return 0, "", false
	}
	return n, head, true
}

// dequeueWords are the reasons GitHub's merge queue gives for taking a
// pull request out (pull_request dequeued's reason), in plain words.
var dequeueWords = map[string]string{
	"ci_failure":         "its tests failed together with the pull requests ahead of it",
	"ci_timeout":         "its tests took too long in the queue",
	"merge_conflict":     "it conflicts with the pull requests ahead of it",
	"branch_protections": "the branch's rules didn't allow it",
	"manual":             "someone took it out",
	"queue_cleared":      "the queue was cleared",
}

// DequeueReason reads GitHub's dequeue reason (any case): "merge" and
// "already_merged" mean it merged.
func (*GitHub) DequeueReason(code string) (words string, merged bool) {
	code = strings.ToLower(strings.TrimSpace(code))
	if code == "merge" || code == "already_merged" {
		return "", true
	}
	return dequeueWords[code], false
}
