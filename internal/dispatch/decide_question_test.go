package dispatch

import (
	"testing"
	"time"
)

// The question label on a pull request with no task (#1395): no builder
// and no reviewer starts, and the hold is open_question naming the pull
// request, so Stuck now's fix says where to answer. Without the label the
// usual rules apply again.
func TestQuestionLabelOnPullRequest(t *testing.T) {
	labelled := func(on bool) Facts {
		f := base()
		f.QuestionLabel = "needs-answer"
		if on {
			f.AskedPRs = map[int]bool{9: true}
		}
		f.WaitingReview = []PRHead{{PR: 9, Head: "aaa", ChangesAsked: true, AnsweredAt: f.Now.Add(-30 * time.Minute)}}
		f.ChangesRequested = []ChangeRequest{{PR: 9, ReviewID: "r1", ReviewAt: f.Now.Add(-time.Hour), Task: "fix-ci-files", AnsweredAt: f.Now.Add(-30 * time.Minute)}}
		f.Starts = []Start{{Role: RoleBuilder, Rule: RuleChanges, PR: 9, ReviewID: "r1", Task: "fix-ci-files", At: f.Now.Add(-45 * time.Minute), CalledIn: true, ClaimGranted: true, LastSeen: f.Now.Add(-40 * time.Minute)}}
		return f
	}
	got := Decide(labelled(true))
	if len(got.Starts) != 0 {
		t.Fatalf("starts %+v, want none while the pull request waits for an answer", got.Starts)
	}
	var hold *Hold
	for i, h := range got.Held {
		if h.Reason == HeldOpenQuestion {
			hold = &got.Held[i]
		}
	}
	if hold == nil || hold.PR != 9 || hold.Task != "#9" || hold.Code != "" {
		t.Fatalf("held %+v, want an open_question hold naming #9", got.Held)
	}
	got = Decide(labelled(false))
	if len(got.Starts) != 1 || got.Starts[0].Role != RoleReviewer || got.Starts[0].PR != 9 {
		t.Fatalf("starts %+v, want the second reviewer once the label is removed", got.Starts)
	}
	for _, h := range got.Held {
		if h.Reason == HeldOpenQuestion {
			t.Errorf("held %+v after the label is removed", h)
		}
	}
}
