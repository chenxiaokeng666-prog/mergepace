package web

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/dispatch"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/mergerule"
	"github.com/mergepace/mergepace/internal/route"
	"github.com/mergepace/mergepace/internal/stuck"
)

// #2524: a head held only by an outsider's request nobody could check shows
// on Stuck as waiting for that check, not as changes_not_fixed: no builder
// is meant to start for it.
func TestOutsiderUncheckedStuckWording(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	h.set(func() {
		h.pulls = append(outsidersUseUpLookups(h), agentPull(1, "h1", -time.Minute))
		h.bodies[1] = "Closes #11"
		h.notes[1] = "[" + noteAs("ghost", "NONE", verdictNote("h1", "Request changes"), -3*time.Hour, false) + "]"
	})
	h.app.keepAnswer(answer(1, "h1", github.ChecksPassing, mergerule.ReviewerAgent, false))
	h.facts(t)
	items := h.app.stuckNow(context.Background(), "acme/app", route.Status{InFlight: []route.InFlight{{Source: "PR #1", PR: 1}}}, nil)
	var kinds []string
	for _, it := range items {
		if it.Ref == "PR #1" {
			kinds = append(kinds, it.Kind)
			if !strings.Contains(it.Why, "Waiting to check who asked for changes") {
				t.Errorf("why: %q", it.Why)
			}
		}
	}
	if len(kinds) != 1 || kinds[0] != stuck.ChangesUnchecked {
		t.Fatalf("stuck for #1: %v, want changes_unchecked", kinds)
	}
}

// The Stuck now page shows a ci_stopped row's fix without the bare Checks
// address, since the row itself links the Checks page.
func TestStuckPageCIStoppedFixWithoutAddress(t *testing.T) {
	t.Parallel()

	app, srv := boardServer(t)
	now := time.Now()
	app.keepAnswer(mergeAnswer{Repo: "acme/app", PR: 2, Head: "abc123", Checked: now, CI: github.ChecksStopped, ciStoppedAt: now.Add(-2 * time.Hour),
		Decision: mergerule.Decision{Outcome: mergerule.Outcome{Kind: mergerule.ReviewerAgent}}})
	code, body := get(t, noFollow(), srv.URL+"/r/acme/app/live")
	if code != http.StatusOK {
		t.Fatalf("%d\n%s", code, body)
	}
	checks := "https://github.com/acme/app/pull/2/checks"
	if !strings.Contains(body, `href="`+checks+`"`) {
		t.Fatalf("row doesn't link the Checks page:\n%s", body)
	}
	if n, links := strings.Count(body, checks), strings.Count(body, `href="`+checks+`"`); n != links {
		t.Errorf("Checks address shown %d times, want only in links (%d):\n%s", n, links, body)
	}
}

// Stuck now lists an agent's pull request with a merge conflict on its
// head, since the conflict was first seen, ahead of "could be merged", and
// says whether Mergepace starts a builder for it.
func TestStuckNowMergeConflict(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	app := h.app
	a := answer(5, "h5", github.ChecksPassing, mergerule.AgentMerges, true)
	a.conflict, a.base, a.conflictAt = true, "main", dispatchNow.Add(-2*time.Hour)
	app.keepAnswer(a)
	inFlight := route.Status{InFlight: []route.InFlight{{Source: "PR #5", PR: 5}}}
	items := app.stuckNow(context.Background(), "acme/app", inFlight, nil)
	if len(items) != 1 || items[0].Kind != stuck.MergeConflict || items[0].Ref != "PR #5" || !items[0].Since.Equal(a.conflictAt) {
		t.Fatalf("conflict: %+v", items)
	}
	if want := "PR #5 has had a merge conflict with main for 2 h."; items[0].Why != want {
		t.Fatalf("why = %q, want %q", items[0].Why, want)
	}
	if !strings.Contains(items[0].Fix, "no builder was started") {
		t.Fatalf("dispatcher off: fix = %q", items[0].Fix)
	}
	app.Launch.Held = func(string) []dispatch.HeldReason { return nil }
	if items := app.stuckNow(context.Background(), "acme/app", inFlight, nil); len(items) != 1 || !strings.HasPrefix(items[0].Fix, "Mergepace starts a builder to merge main into its branch") {
		t.Fatalf("dispatcher on: %+v", items)
	}
	a.Draft = true
	app.keepAnswer(a)
	if items := app.stuckNow(context.Background(), "acme/app", inFlight, nil); len(items) != 0 {
		t.Fatalf("draft: %+v", items)
	}
}

// #2480: a person's pull request with passing tests that holds files tasks
// wait for is a pull_blocks_tasks item with those tasks and the fix. An
// agent's pull request, a red one, a draft and one that blocks no task
// aren't listed, and nothing is read from the code host.
func TestStuckNowPullBlocksTasks(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	app := h.app
	passedAt := dispatchNow.Add(-3 * time.Hour)
	// The opener comes from the queue (the git host's open pull requests),
	// so no pr_opened event is kept for these (#4087).
	for _, pr := range []int{5, 6, 7, 8, 9} {
		app.Events.Add(events.Event{At: passedAt, Repo: "acme/app", Kind: events.CIPassed, PR: pr})
		// A merge check run again on the same head doesn't move "since".
		app.Events.Add(events.Event{At: passedAt.Add(time.Hour), Repo: "acme/app", Kind: events.MergeCheck, PR: pr})
	}
	for _, pr := range []int{5, 6, 8} {
		app.keepAnswer(answer(pr, "h", github.ChecksPassing, mergerule.ReviewerAgent, false))
	}
	app.keepAnswer(answer(7, "h", github.ChecksFailing, mergerule.ReviewerAgent, false))
	draft := answer(9, "h", github.ChecksPassing, mergerule.ReviewerAgent, false)
	draft.Draft = true
	app.keepAnswer(draft)
	q := &route.Queue{PullBlocks: []route.PullBlock{
		{PR: 5, Tasks: []string{"#31", "#32"}, Author: "sjn"},
		{PR: 6, Tasks: []string{"#33"}, Author: "bot", Agent: true},
		{PR: 7, Tasks: []string{"#34"}, Author: "sjn"},
		{PR: 9, Tasks: []string{"#35"}, Author: "sjn"},
	}}
	total := func() (n int) {
		h.mu.Lock()
		defer h.mu.Unlock()
		for _, c := range h.reads {
			n += c
		}
		return n
	}
	// What stuck now reads without any blocking pull request: the base.
	app.stuckNow(context.Background(), "acme/app", route.Status{}, &route.Queue{})
	base := total()
	var got []stuck.Item
	for _, it := range app.stuckNow(context.Background(), "acme/app", route.Status{}, q) {
		if it.Kind == stuck.PullBlocksTasks {
			got = append(got, it)
		}
	}
	if len(got) != 1 || got[0].Ref != "PR #5" || !got[0].Since.Equal(passedAt) {
		t.Fatalf("items %+v, want only PR #5 since its tests passed", got)
	}
	if got[0].Why != "PR #5 (green CI) holds files that tasks #31 and #32 wait on." ||
		got[0].Fix != "Review or merge PR #5, or close it to free its files." {
		t.Errorf("item %+v, want the tasks and the fix in plain words", got[0])
	}
	if n := total(); n != base {
		t.Errorf("code host reads went from %d to %d, want none added", base, n)
	}
}

// #4087: a person's green pull request whose pr_opened event is long gone
// still shows (the opener comes from the queue), and tests that passed on
// an older head don't count as "since".
func TestStuckNowPullBlocksOldOpenedEvent(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	app := h.app
	pushedAt := dispatchNow.Add(-5 * time.Hour)
	passedAt := dispatchNow.Add(-4 * time.Hour)
	// PR 5: passed on an older head, pushed again, passed again.
	app.Events.Add(events.Event{At: pushedAt.Add(-2 * time.Hour), Repo: "acme/app", Kind: events.CIPassed, PR: 5})
	app.Events.Add(events.Event{At: pushedAt, Repo: "acme/app", Kind: events.PRPushed, PR: 5, Detail: "abc"})
	app.Events.Add(events.Event{At: passedAt, Repo: "acme/app", Kind: events.CIPassed, PR: 5})
	// PR 6: pushed, tests haven't passed on that head yet.
	app.Events.Add(events.Event{At: pushedAt.Add(-2 * time.Hour), Repo: "acme/app", Kind: events.CIPassed, PR: 6})
	app.Events.Add(events.Event{At: pushedAt, Repo: "acme/app", Kind: events.PRPushed, PR: 6, Detail: "abc"})
	for _, pr := range []int{5, 6} {
		app.keepAnswer(answer(pr, "h", github.ChecksPassing, mergerule.ReviewerAgent, false))
	}
	q := &route.Queue{PullBlocks: []route.PullBlock{
		{PR: 5, Tasks: []string{"#31"}, Author: "sjn"},
		{PR: 6, Tasks: []string{"#32"}, Author: "sjn"},
	}}
	var got []stuck.Item
	for _, it := range app.stuckNow(context.Background(), "acme/app", route.Status{}, q) {
		if it.Kind == stuck.PullBlocksTasks {
			got = append(got, it)
		}
	}
	if len(got) != 1 || got[0].Ref != "PR #5" || !got[0].Since.Equal(passedAt) {
		t.Fatalf("items %+v, want only PR #5 since its tests passed on the current head", got)
	}
}
