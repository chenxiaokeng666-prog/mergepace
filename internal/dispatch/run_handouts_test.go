package dispatch

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/launcher"
)

func TestRunReviewerStartIsAHandout(t *testing.T) {
	h := newHarness(t)
	h.runner.Events = &events.Log{}
	h.addLauncher("l-reviewer0001", "acme/app", launcher.RoleReviewer)
	h.facts = RepoFacts{WaitingReview: []PRHead{{PR: 7, Head: "abc1234567890"}}}
	h.run()

	made := h.store.made(0)
	if len(made) != 1 {
		t.Fatalf("starts: %+v", made)
	}
	live := LiveHandouts(h.runner.Events.Recent("acme/app", events.KeepPerRepo), h.clock.Now())
	if len(live) != 1 || live[0].PR != 7 || live[0].Head != "abc1234567890" || live[0].StartID != made[0].ID || live[0].Agent != "" {
		t.Fatalf("hand-outs after a reviewer start: %+v (start %s)", live, made[0].ID)
	}
}

func TestRunFailedReviewerStartIsNoHandout(t *testing.T) {
	h := newHarness(t)
	h.runner.Events = &events.Log{}
	h.kind.SetOutcome(launcher.Outcome{Result: launcher.ResultFailed, Detail: "no"}, nil)
	h.addLauncher("l-reviewer0001", "acme/app", launcher.RoleReviewer)
	h.facts = RepoFacts{WaitingReview: []PRHead{{PR: 7, Head: "abc1234567890"}}}
	h.run()
	if live := LiveHandouts(h.runner.Events.Recent("acme/app", events.KeepPerRepo), h.clock.Now()); len(live) != 0 {
		t.Fatalf("a failed start left hand-outs: %+v", live)
	}
}

// #761, item 3: a reviewer run handed the head between the decision and the
// start (a connector's can_merge) keeps it: the runner checks the open
// hand-outs under the hand-out lock and starts no second reviewer for it.
func TestRunNoReviewerForAHeadHandedMeanwhile(t *testing.T) {
	h := newHarness(t)
	h.runner.Events = &events.Log{}
	h.addLauncher("l-reviewer0001", "acme/app", launcher.RoleReviewer)
	h.facts = RepoFacts{WaitingReview: []PRHead{{PR: 7, Head: "abc1234567890"}}}
	facts := h.runner.RepoFacts
	h.runner.RepoFacts = func(ctx context.Context, repo string) (RepoFacts, error) {
		f, err := facts(ctx, repo)
		// After the facts are read: Decide doesn't see this hand-out.
		h.runner.Events.Add(HandoutEvent(repo, Handout{PR: 7, Head: "abc1234567890", Agent: "octo/reviewer", At: h.clock.Now()}))
		return f, err
	}
	h.run()
	if made := h.store.made(0); len(made) != 0 {
		t.Fatalf("started a second reviewer for a handed-out head: %+v", made)
	}
	live := LiveHandouts(h.runner.Events.KeptLonger("acme/app"), h.clock.Now())
	if len(live) != 1 || live[0].Agent != "octo/reviewer" {
		t.Fatalf("hand-outs: %+v", live)
	}
}

// A refused reviewer start gives its head back with an end event, so the
// hand-out recorded before the launcher call doesn't hold the head.
func TestRunFailedReviewerStartEndsItsHandout(t *testing.T) {
	h := newHarness(t)
	h.runner.Events = &events.Log{}
	h.kind.SetOutcome(launcher.Outcome{Result: launcher.ResultLimited, Detail: "later"}, nil)
	h.addLauncher("l-reviewer0001", "acme/app", launcher.RoleReviewer)
	h.facts = RepoFacts{WaitingReview: []PRHead{{PR: 7, Head: "abc1234567890"}}}
	h.run()
	kept := h.runner.Events.KeptLonger("acme/app")
	if len(kept) != 2 || kept[0].Kind != events.ReviewHandoutEnded || kept[1].Kind != events.ReviewHandedOut {
		t.Fatalf("events: %+v", kept)
	}
	if live := LiveHandouts(kept, h.clock.Now()); len(live) != 0 {
		t.Fatalf("a limited start left hand-outs: %+v", live)
	}
}

// #884: the start is recorded with the hand-out lock given back, so a slow
// database never holds up the repository's can_merge hand-outs; the
// hand-out is already recorded by then.
func TestRunRecordsReviewerStartOutsideTheHandoutLock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.runner.Events = &events.Log{}
		h.addLauncher("l-reviewer0001", "acme/app", launcher.RoleReviewer)
		h.facts = RepoFacts{WaitingReview: []PRHead{{PR: 7, Head: "abc1234567890"}}}
		calls := 0
		h.store.adding = func(s launcher.Start) {
			calls++
			got := make(chan struct{})
			go func() {
				LockHandouts(s.Repo)()
				close(got)
			}()
			select {
			case <-got:
			case <-time.After(2 * time.Second):
				t.Error("AddStart ran with the hand-out lock held")
			}
			live := LiveHandouts(h.runner.Events.KeptLonger(s.Repo), h.clock.Now())
			if len(live) != 1 || live[0].StartID != s.ID {
				t.Errorf("hand-outs while recording start %s: %+v", s.ID, live)
			}
		}
		h.run()
		if made := h.store.made(0); calls != 1 || len(made) != 1 {
			t.Fatalf("AddStart calls %d, starts %+v", calls, made)
		}
	})
}

// #884: a reviewer start whose ID is already taken gives that hand-out back
// and hands the head to the start under its new ID.
func TestRunReviewerStartIDTakenMovesTheHandout(t *testing.T) {
	h := newHarness(t)
	h.runner.Events = &events.Log{}
	h.addLauncher("l-reviewer0001", "acme/app", launcher.RoleReviewer)
	h.facts = RepoFacts{WaitingReview: []PRHead{{PR: 7, Head: "abc1234567890"}}}
	h.store.takenOnce = true
	h.run()
	made := h.store.made(0)
	if len(made) != 1 {
		t.Fatalf("starts: %+v", made)
	}
	kept := h.runner.Events.KeptLonger("acme/app")
	live := LiveHandouts(kept, h.clock.Now())
	if len(live) != 1 || live[0].StartID != made[0].ID {
		t.Fatalf("hand-outs: %+v (start %s)", live, made[0].ID)
	}
	ended := 0
	for _, e := range kept {
		if e.Kind == events.ReviewHandoutEnded {
			ended++
		}
	}
	if ended != 1 || len(kept) != 3 {
		t.Fatalf("want the first ID's hand-out and its end, then the new one: %+v", kept)
	}
}

// #884: a start that can't be recorded gives its head back.
func TestRunUnrecordedReviewerStartEndsItsHandout(t *testing.T) {
	h := newHarness(t)
	h.runner.Events = &events.Log{}
	h.addLauncher("l-reviewer0001", "acme/app", launcher.RoleReviewer)
	h.facts = RepoFacts{WaitingReview: []PRHead{{PR: 7, Head: "abc1234567890"}}}
	h.store.addErr = errors.New("database down")
	h.run()
	if made := h.store.made(0); len(made) != 0 {
		t.Fatalf("starts: %+v", made)
	}
	kept := h.runner.Events.KeptLonger("acme/app")
	if live := LiveHandouts(kept, h.clock.Now()); len(live) != 0 || len(kept) != 2 {
		t.Fatalf("an unrecorded start kept its hand-out: %+v", kept)
	}
}

// #840, item 1: a hand-out the facts saw ended by a counted review (a
// trusted bot's approval, say) doesn't hold its head in the re-check under
// the hand-out lock, which counts no review itself: the reviewer starts.
func TestRunStartsForAHeadFreedByACountedReview(t *testing.T) {
	h := newHarness(t)
	h.runner.Events = &events.Log{}
	h.addLauncher("l-reviewer0001", "acme/app", launcher.RoleReviewer)
	at := h.clock.Now().Add(-5 * time.Minute)
	handed := HandoutEvent("acme/app", Handout{PR: 7, Head: "abc1234567890", Agent: "octo/reviewer", At: at})
	review := events.Event{At: at.Add(time.Minute), Repo: "acme/app", Kind: events.Review, PR: 7, Agent: "trusted-bot", Detail: "approved abc123456789"}
	h.runner.Events.Add(handed)
	h.runner.Events.Add(review)
	kept := h.runner.Events.KeptLonger("acme/app")
	counts := func(login string, _ int) bool { return login == "trusted-bot" }
	h.facts = RepoFacts{
		WaitingReview: []PRHead{{PR: 7, Head: "abc1234567890"}},
		ReviewEvents:  kept,
		Handouts:      LiveHandoutsCounting(kept, h.clock.Now(), counts),
	}
	if len(h.facts.Handouts) != 0 {
		t.Fatalf("the counted review didn't end the hand-out: %+v", h.facts.Handouts)
	}
	h.run()
	if made := h.store.made(0); len(made) != 1 || made[0].PR != 7 {
		t.Fatalf("no reviewer started for a head a counted review freed: %+v\n%s", made, h.logs.String())
	}
}
