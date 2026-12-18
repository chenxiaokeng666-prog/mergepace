package web

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/dispatch"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/mergerule"
	"github.com/mergepace/mergepace/internal/route"
)

// noTestsSite is approvedSite (#42 approved by a writer, its task claimed
// by an agent, Mergepace merging on when on is true) with no check at all
// on its head, pushed long ago, and "Needs no tests" listing web/**. lock
// keeps the server's default minimum, which lists no folder; otherwise it
// is turned off so the repository's own rules decide.
func noTestsSite(t *testing.T, on, lock bool) (*Server, *prHost) {
	t.Helper()
	app, h := approvedSite(t, on)
	for _, c := range []*config.Config{&app.Config, &app.Settings.Base} {
		c.Merge.NeedsNoTests = []string{"web/**"}
		if !lock {
			c.Lock = config.Lock{Merge: config.MergeLock{Mode: config.LockOpen}}
		}
	}
	h.mu.Lock()
	h.noRuns = true
	h.mu.Unlock()
	return app, h
}

// A pull request no check ran on, whose files all match "Needs no tests",
// is merged by Mergepace like one whose CI passed (#3912); one changed
// file outside the patterns, a failing or pending check, or a server
// minimum that lists no folder keeps it waiting.
func TestNeedsNoTestsMergepaceMerges(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name   string
		lock   bool
		edit   func(h *prHost)
		ci     string
		merged bool
	}{
		{name: "every file covered", ci: "none", merged: true},
		{name: "one file outside", ci: "none", edit: func(h *prHost) { h.files = `[{"filename":"web/app.ts"},{"filename":"src/main.go"}]` }},
		{name: "a failing check", ci: "failing", edit: func(h *prHost) { h.noRuns, h.ci = false, "failure" }},
		{name: "a pending status", ci: "pending", edit: func(h *prHost) {
			h.statuses = `{"state":"pending","total_count":1,"statuses":[{"context":"ci","state":"pending"}]}`
		}},
		{name: "minimum lists no folder", ci: "none", lock: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			app, h := noTestsSite(t, true, c.lock)
			if c.edit != nil {
				h.mu.Lock()
				c.edit(h)
				h.mu.Unlock()
			}
			ans, err := app.decideMerge(context.Background(), "acme/app", 42)
			if err != nil {
				t.Fatal(err)
			}
			if ans.CI != c.ci {
				t.Fatalf("CI %q, want %q", ans.CI, c.ci)
			}
			if ans.testsPass() != c.merged || ans.Allowed != c.merged {
				t.Fatalf("testsPass=%v allowed=%v, want %v: %s", ans.testsPass(), ans.Allowed, c.merged, ans.Why)
			}
			app.runCheck(context.Background(), "acme/app", 42, 0)
			got := merges(h)
			if want := []string{"PUT squash abc123"}; c.merged != reflect.DeepEqual(got, want) {
				t.Fatalf("merges %v, merged want %v", got, c.merged)
			}
		})
	}
}

// Covered by "Needs no tests" and waiting for a reviewer agent (no
// approval yet): it waits for a reviewer, so Mergepace starts and hands
// out one, as for passing CI; a file outside the patterns keeps today's
// wait for tests, with no reviewer (#3912).
func TestNeedsNoTestsWaitsForReviewer(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name    string
		files   string
		waiting bool
	}{
		{name: "covered", files: `[{"filename":"web/app.ts"}]`, waiting: true},
		{name: "one file outside", files: `[{"filename":"web/app.ts"},{"filename":"src/main.go"}]`},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			app, h := noTestsSite(t, false, false)
			h.mu.Lock()
			h.comments, h.files = `[]`, c.files
			h.mu.Unlock()
			ans, err := app.decideMerge(context.Background(), "acme/app", 42)
			if err != nil {
				t.Fatal(err)
			}
			if got := waitsForReviewer(ans); got != c.waiting {
				t.Fatalf("waitsForReviewer=%v, want %v: %+v", got, c.waiting, ans.Decision)
			}
			if got := app.reviewWaits(ans); got != c.waiting {
				t.Fatalf("reviewWaits=%v, want %v", got, c.waiting)
			}
		})
	}
}

// The Overview's count of merges waiting counts a covered pull request
// the rules allow as ready, as for passing CI, and not one with a file
// outside the patterns (#3912).
func TestNeedsNoTestsCountsReady(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name  string
		files string
		want  int
	}{
		{name: "covered", files: `[{"filename":"web/app.ts"}]`, want: 1},
		{name: "one file outside", files: `[{"filename":"web/app.ts"},{"filename":"src/main.go"}]`},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			app, h := noTestsSite(t, false, false) // merging off: it stays open
			h.mu.Lock()
			h.files = c.files
			h.mu.Unlock()
			app.runCheck(context.Background(), "acme/app", 42, 0)
			if got := app.mergesWaiting("acme/app", []route.InFlight{{PR: 42}}); got != c.want {
				t.Fatalf("mergesWaiting %d, want %d", got, c.want)
			}
		})
	}
}

// The dispatcher reads a kept decision that counted "Needs no tests" as
// it reads passing CI: waiting for a reviewer (one is started) or ready to
// merge. Without that count, no checks still waits, and a failing check
// never counts, whatever the flag says (#3912).
func TestNeedsNoTestsDispatchFacts(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	h.set(func() {
		h.pulls = []string{
			agentPull(1, "h1", -time.Hour), agentPull(2, "h2", -time.Hour), agentPull(3, "h3", -time.Hour),
			agentPull(4, "h4", -time.Hour), agentPull(5, "h5", -time.Hour),
		}
	})
	covered := func(a mergeAnswer) mergeAnswer { a.noTests = true; return a }
	h.app.keepAnswer(covered(answer(1, "h1", github.ChecksNone, mergerule.ReviewerAgent, false))) // waits for a reviewer
	h.app.keepAnswer(covered(answer(2, "h2", github.ChecksNone, mergerule.AgentMerges, true)))    // ready to merge
	h.app.keepAnswer(answer(3, "h3", github.ChecksNone, mergerule.ReviewerAgent, false))          // not covered: waits for tests
	h.app.keepAnswer(answer(4, "h4", github.ChecksNone, mergerule.AgentMerges, true))             // not covered
	h.app.keepAnswer(covered(answer(5, "h5", github.ChecksFailing, mergerule.ReviewerAgent, false)))

	f := h.facts(t)
	if len(f.WaitingReview) != 1 || f.WaitingReview[0] != (dispatch.PRHead{PR: 1, Head: "h1"}) {
		t.Fatalf("waiting review: %+v", f.WaitingReview)
	}
	if len(f.ReadyToMerge) != 1 || f.ReadyToMerge[0] != (dispatch.PRHead{PR: 2, Head: "h2"}) {
		t.Fatalf("ready to merge: %+v", f.ReadyToMerge)
	}
}
