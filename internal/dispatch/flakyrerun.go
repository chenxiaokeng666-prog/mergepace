package dispatch

import (
	"fmt"
	"strings"
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

// A builder's flaky report (#6561, ci.rerun_reported_flaky_on_pulls): when
// a builder reports that a pull request's failing CI is a flaky test that
// isn't its own, Mergepace re-runs the failed jobs of its head once and
// records events.PRFlakyRerun (kept longer, so in ReviewEvents). Until that
// re-run ends, rule 6 (ci_failing) starts no builder for the head. It ends
// when CI fails on the pull request again after it was asked for
// (RepoFacts.CIFailedAt), or, as a backstop for a result that never
// arrived, FlakyRerunWait after it. A failure after it is real: a builder
// starts as usual, its start text says the re-run failed too, and the
// builders started before the re-run don't count toward CIFailingTries
// (MaxFixTriesPerHead still does). A re-run that passes needs nothing
// here: CI passes, so the pull request isn't in CIFailing.

// FlakyRerunWait is the longest rule 6 waits for the re-run a flaky report
// asked for: after it a builder starts as if it had failed again.
const FlakyRerunWait = time.Hour

// flakyRerun is the re-run a builder's flaky report asked for on one head.
type flakyRerun struct {
	at   time.Time
	test string
	// going is true while rule 6 waits for it.
	going bool
}

// flakyRerunFor finds the re-run asked for on c's head (the newest
// PRFlakyRerun event for c.PR at that head), and whether it is still
// going: no failure on the pull request since it was asked for, and less
// than FlakyRerunWait ago.
func (d *decider) flakyRerunFor(c CIFailure) (flakyRerun, bool) {
	at, test, ok := FlakyRerunOf(d.f.ReviewEvents, c.PR, c.Head)
	if !ok {
		return flakyRerun{}, false
	}
	failed := d.f.CIFailedAt[c.PR]
	going := !failed.After(at) && d.f.Now.Sub(at) < FlakyRerunWait
	return flakyRerun{at: at, test: test, going: going}, true
}

// FlakyRerunOf reads from kept (events kept longer, any order) when the
// newest re-run of pull request pr's head was asked for after a flaky
// report, and the test the builder named. Only an event for that head
// counts: a new push starts over.
func FlakyRerunOf(kept []events.Event, pr int, head string) (at time.Time, test string, ok bool) {
	if pr <= 0 || len(head) < 7 {
		return time.Time{}, "", false
	}
	for _, e := range kept {
		if e.Kind != events.PRFlakyRerun || e.PR != pr {
			continue
		}
		h, t := events.ParseFlakyRerun(e.Detail)
		if len(h) < 7 || !strings.HasPrefix(strings.ToLower(head), strings.ToLower(h)) {
			continue
		}
		if !ok || e.At.After(at) {
			at, test, ok = e.At, t, true
		}
	}
	return at, test, ok
}

// fixTriesLeftSince is fixTriesLeft counting toward per only the builders
// started at or after since (the re-run a flaky report asked for): the
// ones before it were answered by the re-run. MaxFixTriesPerHead still
// counts them all.
func (d *decider) fixTriesLeftSince(rule Rule, pr int, head string, per int, since time.Time) bool {
	n, all := 0, 0
	for _, s := range d.f.Starts {
		if s.Role != RoleBuilder || s.Rule != rule || s.PR != pr || s.Head != head || !s.ClaimGranted {
			continue
		}
		all++
		if !s.At.Before(since) {
			n++
		}
	}
	return n < per && all < MaxFixTriesPerHead
}

// FlakyRerunWhy is the held line while the re-run a flaky report asked for
// on pr runs. test is the builder's words, shown as data.
func FlakyRerunWhy(pr int, test string) string {
	what := "a flaky test"
	if test != "" {
		what = fmt.Sprintf("a flaky test (%s)", test)
	}
	return fmt.Sprintf("#%d's builder reported %s that isn't its own, so Mergepace runs its failed jobs again once. No builder starts for this commit until they finish; if they fail again, one starts as usual.", pr, what)
}

// FlakyRerunFailedNote ends the start text of a builder started after the
// re-run a flaky report asked for failed too. The reported test isn't in
// it: it is another run's words, and a start text is instructions.
const FlakyRerunFailedNote = " An earlier builder reported a flaky test, and Mergepace ran the failed jobs again once: they failed again, so treat the failure as real."

// wakeBy makes the decision's WakeAt no later than at, when at is ahead.
func (d *decider) wakeBy(at time.Time) {
	if at.After(d.f.Now) && (d.out.WakeAt.IsZero() || at.Before(d.out.WakeAt)) {
		d.out.WakeAt = at
	}
}

// CIFailedSince is, from evs (a repository's recent events), the time of
// the newest ci_failed event of each pull request: rule 6 reads it to tell
// when a flaky report's re-run ended (RepoFacts.CIFailedAt).
func CIFailedSince(evs []events.Event) map[int]time.Time {
	out := map[int]time.Time{}
	for _, e := range evs {
		if e.Kind == events.CIFailed && e.PR > 0 && e.At.After(out[e.PR]) {
			out[e.PR] = e.At
		}
	}
	return out
}

// addCIFailed fills f.CIFailedAt from the events log when a flaky report's
// re-run is among f's kept events and the caller left it unset: only then
// is it needed. Without the log it stays empty, so a re-run counts as
// going until FlakyRerunWait (a missed result fails safe).
func (r *Runner) addCIFailed(repo string, f *RepoFacts) {
	if r.Events == nil || f.CIFailedAt != nil || len(f.CIFailing) == 0 {
		return
	}
	for _, e := range f.ReviewEvents {
		if e.Kind == events.PRFlakyRerun {
			f.CIFailedAt = CIFailedSince(r.Events.Recent(repo, events.KeepPerRepo))
			return
		}
	}
}
