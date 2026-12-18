package route

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/github"
)

const fixHead = "aaaaaaaaaaaa1111"

// fixHoldFake: PR #36 closes #10, whose Paths line also names
// docs/merge-rules.md, a file the pull request doesn't change. #11 is a
// new task that needs that file.
func fixHoldFake() *fake {
	f := &fake{
		issues: []github.Issue{
			{Number: 10, Title: "The fix", Body: "Paths: internal/web/merge.go, docs/merge-rules.md"},
			{Number: 11, Title: "New work", Body: "Paths: docs/merge-rules.md"},
		},
		open:   []github.PullRequest{samePull(36, "claude/10-fix", "claude[bot]", 10)},
		files:  map[int][]string{36: {"internal/web/merge.go"}},
		recent: []github.PullRequest{merged(1), merged(1.5), merged(2)},
	}
	f.open[0].Head.SHA = fixHead
	return f
}

func fixHoldRouter(t *testing.T, f *fake) (*Router, *events.Log) {
	t.Helper()
	r := newRouter(t, f)
	log := &events.Log{}
	r.Events = log
	return r, log
}

func review(pr int, detail string, at time.Time) events.Event {
	return events.Event{Repo: "acme/app", Kind: events.Review, PR: pr, Agent: "rev", Detail: detail, At: at}
}

func TestFixHoldsKeepNewWorkOffTheTasksFiles(t *testing.T) {
	t.Parallel()
	f := fixHoldFake()
	r, log := fixHoldRouter(t, f)
	log.Add(review(36, "changes_asked "+fixHead[:12], now.Add(-time.Hour)))

	// New work that needs the file is skipped as held by PR #36.
	res := next(t, r, "builder-2")
	if res.Status == Assigned {
		t.Fatalf("got %+v, want #11 held back", res.Task)
	}
	var skip *Skip
	for i := range res.Skipped {
		if res.Skipped[i].Task == "#11" {
			skip = &res.Skipped[i]
		}
	}
	if skip == nil || skip.Kind != SkipFiles || skip.With != "PR #36" || len(skip.Blockers) != 1 || skip.Blockers[0] != "#36" {
		t.Fatalf("skipped = %+v, want #11 held by PR #36", res.Skipped)
	}
	// A claim on the file by a task with no pull request is refused too.
	c, err := r.Claim(context.Background(), "acme/app", "octo/builder-3", "#11", []string{"docs/merge-rules.md"})
	if err != nil {
		t.Fatal(err)
	}
	if c.Status != Conflict {
		t.Fatalf("claim = %+v, want a conflict with PR #36", c)
	}
	// The fix builder for the pull request isn't held by it, and may claim
	// the file the review asks for.
	c, err = r.Claim(context.Background(), "acme/app", "octo/builder-a", "#10", []string{"internal/web/merge.go", "docs/merge-rules.md"})
	if err != nil {
		t.Fatal(err)
	}
	if c.Status != Assigned {
		t.Fatalf("fix claim = %+v, want assigned", c)
	}
}

func TestFixHoldsEndWithNewHeadOrApproval(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		more []events.Event
		head string
	}{
		"no review":    {nil, fixHead},
		"new head":     {nil, "bbbbbbbbbbbb2222"},
		"approved":     {[]events.Event{review(36, "approved "+fixHead[:12], now.Add(-time.Minute))}, fixHead},
		"other commit": {[]events.Event{review(36, "changes_asked cccccccccccc3333", now.Add(-time.Minute))}, "dddddddddddd4444"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := fixHoldFake()
			f.open[0].Head.SHA = tc.head
			r, log := fixHoldRouter(t, f)
			if name != "no review" {
				log.Add(review(36, "changes_asked "+fixHead[:12], now.Add(-time.Hour)))
			}
			for _, e := range tc.more {
				log.Add(e)
			}
			res := next(t, r, "builder-2")
			if res.Status != Assigned || res.Task.Ref != "#11" {
				t.Fatalf("got %s %+v (skipped %+v), want #11: the pull request holds only its changed files", res.Status, res.Task, res.Skipped)
			}
		})
	}
}

func TestChangesAskedNeedsTheCurrentHead(t *testing.T) {
	t.Parallel()
	heads := map[int]string{1: fixHead, 2: fixHead, 3: fixHead}
	evs := []events.Event{
		review(1, "changes_asked "+fixHead[:12], now.Add(-3*time.Hour)),
		review(1, "approved "+fixHead[:12], now.Add(-2*time.Hour)),
		review(1, "changes_asked "+fixHead[:12], now.Add(-time.Hour)), // asked again after the approval
		review(2, "changes_asked "+fixHead[:12], now.Add(-3*time.Hour)),
		{Repo: "acme/app", Kind: events.Approved, PR: 2, Detail: fixHead[:12], At: now.Add(-time.Hour)},
		review(3, "changes_asked eeeeeeeeeeee5555", now),
		review(9, "changes_asked "+fixHead[:12], now), // not open
	}
	got := changesAsked(evs, heads)
	if !got[1] || got[2] || got[3] || got[9] || len(got) != 1 {
		t.Fatalf("changesAsked = %v, want only #1", got)
	}
}
