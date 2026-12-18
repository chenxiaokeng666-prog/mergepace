package dispatch

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Stalls with no agent working (#6458): a green pull request that waits only
// for agent checks, a red one whose one fixer came before the base moved, a
// review answered without a push. Each rule here gives such a pull request
// another agent within bounds, so a repository never sits with work open and
// nobody on it.

// ChecksTries is how many builders rule checks starts for one head while
// its base stays the same: the first may leave without reporting (its run
// ended, its tool stopped); the second is the retry (#6458).
const ChecksTries = 2

// MaxFixTriesPerHead is the most builders the fix rules (ci_failing,
// checks) start for one head in all, however often the base moves: a
// failure that is the pull request's own stops costing starts (#6458).
const MaxFixTriesPerHead = 4

// SharedFailureMin is how many failing pull requests must share a failing
// test before it is named as one shared cause (#6458).
const SharedFailureMin = 3

// fixTries counts the builders started by rule for pull request pr at head
// whose claim was granted: all of them, and those started since the base
// branch last moved (LastMerge; all of them when no merge is known).
func (d *decider) fixTries(rule Rule, pr int, head string) (sinceBase, all int) {
	for _, s := range d.f.Starts {
		if s.Role != RoleBuilder || s.Rule != rule || s.PR != pr || s.Head != head || !s.ClaimGranted {
			continue
		}
		all++
		if d.f.LastMerge.IsZero() || !s.At.Before(d.f.LastMerge) {
			sinceBase++
		}
	}
	return sinceBase, all
}

// MaxUnclaimedStartsPerHead is the most builders the requested-changes
// rule (rule 5) starts for one review whose runs ended without a claim
// granted and weren't refused one by Mergepace (#6575): runs that never got
// to try, because the agent on the machine can't call Mergepace's tools,
// isn't signed in, or stops at once. They are not an answer to the review
// (noPushAnswer), so they never start a reviewer on the same head again
// (#6572).
const MaxUnclaimedStartsPerHead = 2

// UnclaimedChangesWhy is the held line for a review whose builders all
// ended without claiming anything (#6575).
func UnclaimedChangesWhy(n, pr int) string {
	return fmt.Sprintf("%d builders started for #%d's requested changes ended without claiming anything, so none more is started for that review and no reviewer looks again. Check the agent on the connection they were started through: it may not be allowed to use Mergepace's tools, or not be signed in. Make the changes yourself, or push to start again.", n, pr)
}

// fixTriesLeft reports whether rule may start another builder for pr at
// head: fewer than per tries since the base last moved, and fewer than
// MaxFixTriesPerHead in all. A base that moved after the last tries gives
// one more round: what failed may have been the base's, not the pull
// request's (#6458).
func (d *decider) fixTriesLeft(rule Rule, pr int, head string, per int) bool {
	since, all := d.fixTries(rule, pr, head)
	return since < per && all < MaxFixTriesPerHead
}

// retriedAfterBase reports whether an earlier builder of rule for pr at
// head ran before the base last moved: the next one is told to merge the
// base first.
func (d *decider) retriedAfterBase(rule Rule, pr int, head string) bool {
	since, all := d.fixTries(rule, pr, head)
	return all > since
}

// baseMovedNote ends the start text of a fixer started again because the
// base moved since the last one.
func baseMovedNote(base string) string {
	if base == "" {
		base = "the base branch"
	}
	return fmt.Sprintf(" An earlier builder stopped without a fix, and %s has moved since: merge it into the branch first (no rebase, no force-push), as the failure may have been its.", base)
}

// SharedFailureWhy is the held line for pull requests that fail the same
// test: one cause, likely on the base branch or in the test, not each pull
// request's own.
func SharedFailureWhy(test string, prs []int) string {
	refs := make([]string, 0, len(prs))
	for _, pr := range prs {
		refs = append(refs, fmt.Sprintf("#%d", pr))
	}
	return fmt.Sprintf("%d pull requests fail the same test, %s (%s): the cause is likely shared, on the base branch or in the test itself, not in each pull request. Fix it once; their fixers are started again after it merges.", len(prs), test, strings.Join(refs, ", "))
}

// sharedFailures adds one held line for each failing test that
// SharedFailureMin or more failing agent pull requests share (#6458), so
// people see one cause instead of a stuck line per pull request. Only test
// names count: a job name ("test") is shared by every red pull request
// whatever made it fail. Lines are in a stable order: most pull requests
// first, then by name.
func (d *decider) sharedFailures() {
	by := map[string][]int{}
	for _, c := range d.f.CIFailing {
		seen := map[string]bool{}
		for _, j := range c.Failed {
			for _, n := range j.Tests {
				if n == "" || seen[n] {
					continue
				}
				seen[n] = true
				by[n] = append(by[n], c.PR)
			}
		}
	}
	type shared struct {
		test string
		prs  []int
	}
	var out []shared
	for test, prs := range by {
		prs = slices.Compact(slices.Sorted(slices.Values(prs)))
		if len(prs) >= SharedFailureMin {
			out = append(out, shared{test, prs})
		}
	}
	slices.SortFunc(out, func(a, b shared) int {
		if len(a.prs) != len(b.prs) {
			return len(b.prs) - len(a.prs)
		}
		return strings.Compare(a.test, b.test)
	})
	// One line per group of pull requests: tests failing on exactly the
	// same pull requests are one cause.
	said := map[string]bool{}
	for _, s := range out {
		key := fmt.Sprint(s.prs)
		if said[key] {
			continue
		}
		said[key] = true
		d.holdReason(HeldWaiting, 0, "", SharedFailureWhy(s.test, s.prs))
	}
}

// noPushAnswer reports whether pull request pr's builder answered the
// review that asks for changes without pushing: a comment posted after a
// builder Mergepace started for it called in (answeredByBuilder), from
// when a reviewer started after it counts (at). Then one reviewer reads
// that answer on the same commit. Builders used up with no push and no
// comment are no answer (#6659): a reviewer on the same commit would find
// nothing new, so the pull request waits for a person (fixersExhausted).
// Not after a builder Mergepace found ended without a fix or an answer
// (#6617): the next start is a strong builder, or the review waits for a
// person.
func (d *decider) noPushAnswer(pr int, at time.Time) (time.Time, bool) {
	for _, c := range d.f.ChangesRequested {
		if c.PR == pr && d.checkingSilent(pr, c.ReviewID) {
			// A builder that ended without a fix or an answer is followed
			// by a strong builder or a person, never by a reviewer on the
			// same commit, whatever was posted since (#6617).
			return time.Time{}, false
		}
	}
	if !at.IsZero() && d.answeredByBuilder(pr, at) {
		return at, true
	}
	return time.Time{}, false
}
