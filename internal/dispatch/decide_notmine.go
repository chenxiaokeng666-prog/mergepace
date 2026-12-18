package dispatch

// notMine reports whether c's failing CI isn't the pull request's own
// (CIFailure.NotMine, #6201): then no builder is started for it, and, when
// a builder would have been started otherwise, a hold says why in the
// decision's own words. The fix-main pull request is never one. A pull
// request whose task is held, that waits for an answer or that changes no
// files isn't one a builder would be started for anyway: its own hold
// says so, so none is added here.
func (d *decider) notMine(c CIFailure) bool {
	if c.NotMine == "" || c.FixMain {
		return false
	}
	if c.TaskHeld || d.waitsForAnswer(c.PR, c.Task) || d.emptyPR(c.PR, c.Task) {
		return false
	}
	d.holdReason(HeldWaiting, c.PR, c.Task, c.NotMine)
	return true
}
