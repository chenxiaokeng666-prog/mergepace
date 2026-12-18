package dispatch

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// A builder started for a review's requested changes that got its claim,
// then ended with no push and no comment, is a silent end (#6617;
// launcher.Start.SilentEnd): Mergepace found it on the run's end and
// posted the agent's last words on the pull request. Its review is not
// settled, so a reviewer looking at the same commit again finds nothing
// new (Northwind #2104 waited 4 hours for that): the next start for the
// review is a builder on the strong tier, whatever ChangesTries says, and
// after MaxSilentStrongEnds strong ones ended silent the pull request is
// held for a person, the held line naming what they said.
//
// Mergepace checks a run's end when its worker ends the start, just after
// the run's final report: for SilentCheckWait after that report a review
// whose newest builder ended unchecked waits, so the check, not a
// dispatcher run in between, says what comes next.

// MaxSilentStrongEnds is how many strong builders may end silent for one
// review before it is held for a person.
const MaxSilentStrongEnds = 2

// SilentCheckWait is how long after a builder's run ended its review waits
// for Mergepace's check of that end.
const SilentCheckWait = time.Minute

// maxHeldWords is how much of each builder's last words a held line names.
const maxHeldWords = 120

// silentEnds reads the builders started for review reviewID on pull request
// pr (rule 5) that got their claim: newest is the one started last (ok
// false when there is none), strong how many on the strong tier ended
// silent, and words their last words, oldest first ("" for one that said
// nothing).
func (d *decider) silentEnds(pr int, reviewID string) (newest Start, ok bool, strong int, words []string) {
	var ends []Start
	for _, s := range d.f.Starts {
		if s.Role != RoleBuilder || s.Rule != RuleChanges || s.PR != pr || s.ReviewID != reviewID || !s.ClaimGranted {
			continue
		}
		if !ok || s.At.After(newest.At) {
			newest, ok = s, true
		}
		if !s.SilentEnd.IsZero() && s.Tier == TierStrong {
			ends = append(ends, s)
		}
	}
	slices.SortStableFunc(ends, func(a, b Start) int { return a.At.Compare(b.At) })
	for _, s := range ends {
		words = append(words, s.LastWords)
	}
	return newest, ok, len(ends), words
}

// silentFix is what rule 5 does about c's review after a silent end:
// handled false leaves it to the rule as before (no silent end, or the
// newest builder's end wasn't silent). Otherwise it held the review (its
// newest builder's end is still being checked, or MaxSilentStrongEnds
// strong builders ended silent), or started a strong builder (started).
func (d *decider) silentFix(c ChangeRequest) (handled, started bool) {
	newest, ok, strong, words := d.silentEnds(c.PR, c.ReviewID)
	switch {
	case !ok:
		return false, false
	case d.endUnchecked(newest):
		d.holdReason(HeldAgentWorking, c.PR, "", fmt.Sprintf("The builder for #%d's requested changes just ended: Mergepace is checking whether it pushed or answered.", c.PR))
		d.wakeBy(newest.EndedAt.Add(SilentCheckWait))
		return true, false
	case newest.SilentEnd.IsZero():
		return false, false
	case strong >= MaxSilentStrongEnds:
		d.holdReason(HeldChangesNotFixed, c.PR, c.Task, SilentEndsWhy(strong, c.PR, words))
		return true, false
	}
	st := d.changesStart(c)
	st.Tier = TierStrong
	st.Reason += " The builder before you ended without a fix or an answer: push the fix, or say why in a comment on the pull request."
	d.start(st)
	return true, true
}

// endUnchecked reports whether s's run ended less than SilentCheckWait ago
// and Mergepace hasn't found it silent (yet).
func (d *decider) endUnchecked(s Start) bool {
	return s.SilentEnd.IsZero() && s.Ended && !s.EndedAt.IsZero() && d.f.Now.Sub(s.EndedAt) < SilentCheckWait
}

// postedSilentEnd reports whether answered, the newest comment on pull
// request pr read as its builder's answer (ChangeRequest.AnsweredAt), is
// no later answer than review reviewID's newest builder's silent end: a
// comment from then on is Mergepace's own post of that end (a server that
// writes with a person's token posts as that person), since any later
// builder would be a newer start. It isn't an answer to the review.
func (d *decider) postedSilentEnd(pr int, reviewID string, answered time.Time) bool {
	newest, ok, _, _ := d.silentEnds(pr, reviewID)
	return ok && !newest.SilentEnd.IsZero() && !answered.IsZero() && !answered.Before(newest.SilentEnd)
}

// checkingSilent reports whether review reviewID on pull request pr waits
// for Mergepace's check of its newest builder's end, or that builder ended
// silent: either way no reviewer looks at the same commit again
// (noPushAnswer), since the next start is a builder or a person.
func (d *decider) checkingSilent(pr int, reviewID string) bool {
	newest, ok, _, _ := d.silentEnds(pr, reviewID)
	if !ok {
		return false
	}
	return !newest.SilentEnd.IsZero() || d.endUnchecked(newest)
}

// SilentEndsWhy is the held line for a review whose n strong builders all
// ended without a fix or an answer (#6617), naming what each said: their
// own words, quoted and cut short, as Mergepace posted them on #pr.
func SilentEndsWhy(n, pr int, words []string) string {
	said := make([]string, 0, len(words))
	for _, w := range words {
		if w = strings.TrimSpace(w); w == "" {
			said = append(said, "no reason given")
			continue
		}
		if r := []rune(w); len(r) > maxHeldWords {
			w = string(r[:maxHeldWords]) + "…"
		}
		said = append(said, fmt.Sprintf("%q", w))
	}
	return fmt.Sprintf("%d strong builders started for #%d's requested changes ended without a fix or an answer, so none more is started and no reviewer looks again. They said: %s (posted on #%d). Fix it yourself, or answer what they said and ask for changes again.", n, pr, strings.Join(said, "; "), pr)
}
