package web

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agentrules"
	"github.com/mergepace/mergepace/internal/approvals"
	"github.com/mergepace/mergepace/internal/principles"
)

// approveAnswering records rev's connector approval of #42's head with
// answers, as approve_pr does (#3723).
func approveAnswering(t *testing.T, app *Server, login string, id int64, answers ...approvals.Answer) {
	t.Helper()
	ctx := connectorCtx(login, id)
	clean, err := approvals.CleanAnswers(answers)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := app.approveWith(ctx, "acme/app", 42, login+"/reviewer-1", "abc123", connectorBinding(ctx), clean); err != nil {
		t.Fatal(err)
	}
}

func pass(id string) approvals.Answer { return approvals.Answer{ID: id, Result: approvals.AnswerPass} }

func fail(id, why string) approvals.Answer {
	return approvals.Answer{ID: id, Result: approvals.AnswerFail, Reason: why}
}

// #3723: a reviewer answers the principles it checks through approve_pr,
// stored with its approval, read as comment lines are: a pass, a fail, one
// left unanswered once another is answered, any counting Fail (with a
// comment's Pass) failing it. An approval that doesn't count (its account
// then claimed a task here) adds nothing, and one that answers none leaves
// them waiting.
func TestReviewerPrinciplesThroughApprovePR(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		answers  []approvals.Answer
		comments string
		claimed  bool
		want     string
		holds    bool
	}{
		"pass":            {answers: []approvals.Answer{pass("repo:p1"), pass("repo:p2")}, want: "repo:p1=pass repo:p2=pass"},
		"warn fails":      {answers: []approvals.Answer{pass("repo:p1"), fail("repo:p2", "docs/x.md is wrong")}, want: "repo:p1=pass repo:p2=fail"},
		"unanswered":      {answers: []approvals.Answer{pass("repo:p2")}, want: "repo:p1=fail repo:p2=pass", holds: true},
		"answers none":    {want: "repo:p1=waiting_for_review repo:p2=waiting_for_review", holds: true},
		"other ids":       {answers: []approvals.Answer{pass("repo:p9")}, want: "repo:p1=waiting_for_review repo:p2=waiting_for_review", holds: true},
		"doesn't count":   {answers: []approvals.Answer{pass("repo:p1"), pass("repo:p2")}, claimed: true, want: "repo:p1=waiting_for_review repo:p2=waiting_for_review", holds: true},
		"fail beats pass": {answers: []approvals.Answer{fail("repo:p1", "dead code"), pass("repo:p2")}, comments: `[{"body":"Review on abc123: Approve\nPrinciple repo:p1: Pass\nPrinciple repo:p2: Pass","user":{"login":"lead"}}]`, want: "repo:p1=fail repo:p2=pass", holds: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			app, h, _, _, _ := principleSite(t, reviewerBlocks())
			app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
			approveAnswering(t, app, "rev", 7, c.answers...)
			if c.claimed {
				app.Router.Leases.Grant("acme/app", "rev/reviewer-1", "other-task", nil, time.Hour, time.Now())
			}
			rep := reviewerReport(t, app, h, or(c.comments, `[]`))
			if got := outcomes(rep); got != c.want || rep.holds() != c.holds {
				t.Fatalf("got %s (holds %v), want %s (holds %v)", got, rep.holds(), c.want, c.holds)
			}
		})
	}
}

// The reason sent through approve_pr is outside text: shown on the check in
// a code span, on one line, with its login.
func TestApprovePRPrincipleReasonOnTheCheck(t *testing.T) {
	t.Parallel()
	app, _, _, sums, _ := principleSite(t, reviewerBlocks())
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	approveAnswering(t, app, "rev", 7, fail("repo:p1", "dead `code` @someone"), pass("repo:p2"))
	run42(t, app)
	if sum := lastOf(t, sums()); !strings.Contains(sum, "- ✗ Clean code: the review by rev fails it: `dead 'code' @someone`") {
		t.Fatalf("summary:\n%s", sum)
	}
}

// On a public repository an organization principle is answered only
// through approve_pr: a comment's line for it is ignored, an approval's
// answer counts (and one it leaves out fails it, once it answers any).
func TestApprovePRAnswersOrgPrincipleOnPublicRepo(t *testing.T) {
	t.Parallel()
	app, h, _, _, _ := principleSite(t, nil)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	h.mu.Lock()
	h.comments = `[{"body":"Review on abc123: Approve\nPrinciple org:p1: Fail: from a comment\nPrinciple repo:p1: Pass","user":{"login":"lead"}}]`
	h.mu.Unlock()
	org := agentrules.Rule{Title: "Org", Principle: agentrules.Principle{ID: "org:p1", CheckedBy: agentrules.ByReviewer, WhenFails: agentrules.BlockMerge},
		From: agentrules.From{Level: agentrules.LevelOrganization, Name: "acme"}}
	org2 := agentrules.Rule{Title: "Org 2", Principle: agentrules.Principle{ID: "org:p2", CheckedBy: agentrules.ByReviewer, WhenFails: agentrules.BlockMerge},
		From: agentrules.From{Level: agentrules.LevelOrganization, Name: "acme"}}
	repo := agentrules.Rule{Title: "Repo", Principle: agentrules.Principle{ID: "repo:p1", CheckedBy: agentrules.ByReviewer, WhenFails: agentrules.Warn},
		From: agentrules.From{Level: agentrules.LevelRepository}}
	rules := []agentrules.Rule{org, org2, repo}
	results := func() map[string]principles.Result {
		t.Helper()
		app.forgetMerge("acme/app")
		ans, err := app.decideMerge(context.Background(), "acme/app", 42)
		if err != nil {
			t.Fatal(err)
		}
		got, err := app.reviewerResults(context.Background(), ans, rules, true)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := results(); got["org:p1"].Outcome != "" || got["org:p2"].Outcome != "" || got["repo:p1"].Outcome != principles.Pass {
		t.Fatalf("comment only: %+v", got)
	}
	approveAnswering(t, app, "rev", 7, pass("org:p1"), pass("repo:p1"))
	got := results()
	if got["org:p1"].Outcome != principles.Pass || got["org:p2"].Outcome != principles.Fail || got["repo:p1"].Outcome != principles.Pass {
		t.Fatalf("through approve_pr: %+v", got)
	}
}

// Approvals with answers whose counting can't be checked just now make the
// principles unread (fail closed), never counted.
func TestApprovePRAnswersUncheckedFailClosed(t *testing.T) {
	t.Parallel()
	app, _, _, _, _ := principleSite(t, reviewerBlocks())
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	approveAnswering(t, app, "rev", 7, pass("repo:p1"), pass("repo:p2"))
	ans, err := app.decideMerge(context.Background(), "acme/app", 42)
	if err != nil {
		t.Fatal(err)
	}
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, errors.New("down") }
	if _, err := app.checkPrinciples(context.Background(), ans); err == nil {
		t.Fatal("answers counted while their approval couldn't be checked")
	}
}
