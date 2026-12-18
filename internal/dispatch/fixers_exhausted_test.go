package dispatch

import (
	"strings"
	"testing"
	"time"
)

// #6659: Northwind #2164 on 17 Dec. A review asked for changes, two
// builders called in, claimed the task and ended without pushing or
// commenting. "2 tries with no push" read as the builder's answer, so
// reviewers were started on the same, unchanged commit, each finding no
// answer, before the pull request waited for a person anyway. Now no
// reviewer is started on that commit: the pull request waits for a person
// at once, and the held line says why each builder stopped.
func TestDecideFixersExhaustedNoReviewOnSameHead(t *testing.T) {
	t.Parallel()
	const head = "f6c720e0aa11bb22cc33dd44ee55ff6677889900"
	facts := func(answered time.Time) Facts {
		f := base()
		f.ChangesRequested = []ChangeRequest{{PR: 9, ReviewID: "r1", ReviewAt: ago(5 * time.Hour), Task: "#3", Writer: true, AnsweredAt: answered}}
		f.WaitingReview = []PRHead{{PR: 9, Head: head, ChangesAsked: true, AnsweredAt: answered, WaitingSince: ago(5 * time.Hour)}}
		first := endedStart(changesBuilder("s-00000000b1", 4*time.Hour, 230*time.Minute))
		first.LastWords = "The fix needs a file outside the task's Paths."
		second := endedStart(changesBuilder("s-00000000b2", 3*time.Hour, 170*time.Minute))
		f.Starts = []Start{
			{Role: RoleReviewer, Rule: RuleReview, PR: 9, Head: head, At: ago(6 * time.Hour), CalledIn: true, Ended: true},
			first, second,
		}
		return f
	}
	for _, c := range []struct {
		name     string
		answered time.Time
	}{
		{"no comment at all", time.Time{}},
		// A comment from before any builder for the review called in
		// (the pull request's own builder, a planner's note) isn't their
		// answer: only a real comment after one called in is.
		{"a comment before the builders called in", ago(270 * time.Minute)},
	} {
		d := Decide(facts(c.answered))
		if len(d.Starts) != 0 {
			t.Errorf("%s: starts %+v, want no reviewer on the unchanged head and no builder", c.name, d.Starts)
		}
		var got []Hold
		for _, h := range d.Held {
			if h.PR == 9 && h.Reason != "" {
				got = append(got, h)
			}
		}
		want := FixersFailedWhy(2, 9, []string{
			`ended its run without pushing, saying "The fix needs a file outside the task's Paths."`,
			"ended its run without pushing",
		})
		if len(got) != 1 || got[0].Reason != HeldChangesNotFixed || got[0].Why != want || got[0].Task != "#3" {
			t.Errorf("%s: held %+v, want one %s hold %q", c.name, got, HeldChangesNotFixed, want)
		}
		for _, h := range d.Held {
			if h.Reason == HeldChangesAnswered {
				t.Errorf("%s: hold %+v says the builder answered", c.name, h)
			}
		}
	}

	// A real comment after a builder called in answers the review: one
	// reviewer reads it on the same commit, and no person is asked yet.
	d := Decide(facts(ago(160 * time.Minute)))
	if len(d.Starts) != 1 || d.Starts[0].Role != RoleReviewer || d.Starts[0].Head != head {
		t.Fatalf("answered: starts %+v, want one reviewer at %s", d.Starts, head)
	}
	if strings.Contains(holdText(d.Held), "waits for a person") {
		t.Errorf("answered: held %s, want no hold for a person", holdText(d.Held))
	}
}

// The held line says why each builder stopped, oldest first, from what its
// start's record keeps; a builder's own words are quoted and cut short.
func TestFixerStops(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", maxHeldWords+20)
	for _, c := range []struct {
		name string
		s    Start
		want string
	}{
		{"never called in", Start{}, "never called Mergepace"},
		{"no claim", Start{CalledIn: true, Ended: true, LastWords: "  run limit  "}, `ended without claiming the task, saying "run limit"`},
		{"silent end", Start{CalledIn: true, ClaimGranted: true, Ended: true, SilentEnd: ago(time.Minute)}, "ended without a fix or an answer"},
		{"ended", Start{CalledIn: true, ClaimGranted: true, Ended: true, LastWords: long}, `ended its run without pushing, saying "` + strings.Repeat("a", maxHeldWords) + `…"`},
		{"went quiet", Start{CalledIn: true, ClaimGranted: true}, "stopped calling Mergepace without pushing"},
	} {
		if got := FixerStop(c.s); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}

	f := base()
	newer := changesBuilder("", time.Hour, 50*time.Minute)
	older := endedStart(changesBuilder("", 3*time.Hour, 2*time.Hour))
	refused := endedStart(changesBuilder("", 2*time.Hour, 2*time.Hour))
	refused.HeldBy = 50
	other := endedStart(changesBuilder("", 2*time.Hour, 2*time.Hour))
	other.ReviewID = "r0"
	f.Starts = []Start{newer, refused, other, older}
	d := &decider{f: f}
	got := d.fixerStops(9, "r1")
	if want := []string{"ended its run without pushing", "stopped calling Mergepace without pushing"}; strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("fixerStops = %q, want %q (oldest first, refused and other reviews left out)", got, want)
	}

	why := FixersFailedWhy(2, 9, got)
	for _, w := range []string{
		"2 builders started for #9's requested changes stopped without pushing a fix or answering the review, so it waits for a person",
		"no reviewer looks at the same commit again",
		"The first ended its run without pushing; the second stopped calling Mergepace without pushing.",
		"Fix it yourself, answer the review, or ask for changes again.",
	} {
		if !strings.Contains(why, w) {
			t.Errorf("why %q, want it to contain %q", why, w)
		}
	}
	if w := FixersFailedWhy(5, 9, []string{"a", "b", "c", "d", "e"}); !strings.Contains(w, "the fourth d; the 5th e.") {
		t.Errorf("five stops: %q", w)
	}
}
