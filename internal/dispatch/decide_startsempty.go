package dispatch

import "fmt"

// fixPaceReached reports whether s, a fix start, must wait because the
// claim its agent would ask for is refused with pace_reached right now
// (RepoFacts.FixPaceReached, the answer claim_task gives): the run would
// find nothing and cost a paid start (#6493). It says so in Held, so the
// start is made again once the agents working drop under the target.
// Starts for a broken main, merges and reviews take no such claim.
func (d *decider) fixPaceReached(s StartRequest) bool {
	if !d.f.FixPaceReached || !fixRule(s.Rule) {
		return false
	}
	d.holdReason(HeldWaiting, s.PR, s.Task, fmt.Sprintf("Enough agents are working (target %d): the fix for #%d starts when one finishes, as an agent started now would be told to wait.", d.f.PaceTarget, s.PR))
	return true
}
