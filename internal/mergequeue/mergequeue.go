// Package mergequeue is the area of adapters that add a pull request to
// the code host's own merge queue instead of Mergepace merging it alone: the queue tests the
// queued pull requests together and takes out the one that breaks. Where
// the code host has no queue, Mergepace's own merge train (train.go) does
// the batching.
//
// An adapter is a Queue, registered in a Registry with its Spec on the
// integrations base (Area "merge"). Setup reads it, and the merge path
// adds allowed pull requests to it (internal/web, mergequeue.go). All of a
// code host's own names (its events, branches and reasons) stay in its
// adapter: the core asks the Queue.
//
// Design: docs/design/launch/README.md ("From 1 agent to 1,000 or more",
// "Batching through the code host's own queue", "Merge train when the code
// host has no queue").
package mergequeue

import (
	"context"

	"github.com/mergepace/mergepace/internal/integration"
)

// Area is the integrations area of merge queues.
const Area integration.Area = "merge"

// Queue is a code host's merge queue.
type Queue interface {
	// Name is the registered name, e.g. "example_queue".
	Name() string
	// Spec describes the adapter.
	Spec() integration.Spec
	// Enqueue adds pull request number of repo (owner/name) to the queue,
	// only if its head is still headSHA: when the pull request moved on,
	// it adds nothing and says so in plain words. It isn't retried.
	Enqueue(ctx context.Context, repo string, number int, headSHA string) error
	// Event is the code host's name for the events its queue sends, e.g.
	// "merge_group": what CI and Mergepace's check must run on.
	Event() string
	// CIExample is a short example, in the code host's own words, of
	// making CI run on Event ("" when it has none): the Setup row shows
	// it, so nothing outside the adapter names a vendor's syntax.
	CIExample() string
	// Health says whether the queue's host can be reached now: nil when
	// it can, else why not in plain words.
	Health(ctx context.Context) error
	// Delivery says what a code host delivery (its event and action) is
	// to the queue: NotQueue for any delivery that isn't the queue's.
	Delivery(event, action string) Delivery
	// QueuedPull is the pull request and head commit (a full SHA) that
	// branch, one the queue tests on (with or without refs/heads/),
	// names. ok is false for any other branch.
	QueuedPull(branch string) (pr int, head string, ok bool)
	// DequeueReason is, in plain words, why the queue took a pull request
	// out, from the host's reason code, and whether the code means it
	// merged. An unknown code gives "" (the caller says it generically):
	// the host's own text is never shown.
	DequeueReason(code string) (words string, merged bool)
}

// Delivery is what a code host delivery says about its merge queue.
type Delivery int

const (
	// NotQueue is a delivery that isn't about the queue.
	NotQueue Delivery = iota
	// ChecksRequested: the queue asks for checks on a commit it tests.
	ChecksRequested
	// Dequeued: the queue took a pull request out.
	Dequeued
)

// FullSHA says whether s is a full commit SHA (40 or 64 lowercase hex
// digits).
func FullSHA(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f') {
			return false
		}
	}
	return true
}

// Registry holds the merge-queue adapters by name.
type Registry = integration.Registry[Queue]

var queues Registry

// Queues is the server's registry of merge queues: adapters register in it
// at start-up (cmd/mergepace/kinds.go), and the Setup page reads it.
func Queues() *Registry { return &queues }
