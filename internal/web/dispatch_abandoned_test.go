package web

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/mergerule"
	"github.com/mergepace/mergepace/internal/route"
	"github.com/mergepace/mergepace/internal/stuck"
)

// draftPull is an agent's draft pull request last updated d ago.
func draftPull(n int, head string, d time.Duration) string {
	return strings.Replace(agentPull(n, head, -d), `"state":"open"`, `"state":"open","draft":true`, 1)
}

// An agent's draft nobody has touched for a claim's length (2 hours) hands
// its task out again, to continue that branch (#4285). A fresh draft, or
// one whose task is still held, doesn't.
func TestRepoFactsAbandonedDraft(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		age  time.Duration
		off  string // the conflicts setting, "" for the default (on)
		want int
	}{
		{name: "quiet for three hours", age: 3 * time.Hour, want: 1},
		{name: "quiet for ten minutes", age: 10 * time.Minute, want: 0},
		{name: "conflicts off", age: 3 * time.Hour, off: "off", want: 0},
		{name: "conflicts unreadable", age: 3 * time.Hour, off: "maybe", want: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newDispatchHost(t)
			h.set(func() {
				h.pulls = []string{draftPull(1, "h1", tc.age)}
				h.bodies[1] = "Closes #11"
			})
			a := answer(1, "h1", github.ChecksPassing, mergerule.ReviewerAgent, false)
			a.base, a.Draft = "main", true
			h.app.keepAnswer(a)
			if tc.off != "" {
				h.app.Router.Config.Conflicts = tc.off
			}
			f := h.facts(t)
			if len(f.Conflicts) != tc.want {
				t.Fatalf("conflicts: %+v, want %d", f.Conflicts, tc.want)
			}
			if tc.want == 1 {
				if c := f.Conflicts[0]; !c.Abandoned || c.PR != 1 || c.Head != "h1" || c.Task != "#11" || c.TaskHeld {
					t.Fatalf("conflict: %+v", c)
				}
			}
		})
	}
}

// An approved pull request behind main whose branch update Mergepace gave up
// on (refused) gets a builder to merge main, even with no fresh-base hold
// on this copy; one never tried doesn't (#4285).
func TestRepoFactsApprovedBehindMainRefused(t *testing.T) {
	t.Parallel()

	// tried is what updateMovedBranch remembers of the head: given up on
	// (refused, or every try failed), or updated / already moved (done, but
	// not given up: the stale head must start no builder).
	for _, tc := range []struct {
		name  string
		tried *branchTry
		want  bool
	}{
		{name: "refused", tried: &branchTry{n: 1, done: true, gaveUp: true, first: dispatchNow}, want: true},
		{name: "every try failed", tried: &branchTry{n: branchTriesMax, gaveUp: true, first: dispatchNow}, want: true},
		{name: "updated or already moved", tried: &branchTry{n: 1, done: true, first: dispatchNow}},
		{name: "never tried"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newDispatchHost(t)
			h.set(func() {
				h.pulls = []string{agentPull(1, "h1", -time.Hour)}
				h.bodies[1] = "Closes #11"
			})
			a := answer(1, "h1", github.ChecksPassing, mergerule.ReviewerAgent, true)
			a.base = "main"
			h.app.keepAnswer(a)
			h.app.noteFreshChecked("acme/app", 1, "h1") // no hold on this copy
			if tc.tried != nil {
				h.app.branchTried = newBranchTried()
				h.app.branchTried.Put("acme/app#1@h1", *tc.tried)
			}
			f := h.facts(t)
			if got := len(f.Conflicts) == 1; got != tc.want {
				t.Fatalf("conflicts: %+v, want %v", f.Conflicts, tc.want)
			}
			if tc.want && !f.Conflicts[0].Moved {
				t.Fatalf("conflict: %+v", f.Conflicts[0])
			}
		})
	}
}

// Stuck lists an agent's draft nobody works on once it has had no news for a
// claim's length, and never a fresh one or one an agent is on (#4285).
func TestStuckPRsAbandonedDraft(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		age   time.Duration
		agent bool
		want  bool
	}{
		{name: "quiet for three hours", age: 3 * time.Hour, want: true},
		{name: "quiet for ten minutes", age: 10 * time.Minute},
		{name: "quiet, but an agent is on it", age: 3 * time.Hour, agent: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newDispatchHost(t)
			h.set(func() { h.pulls = []string{draftPull(1, "h1", tc.age)} })
			a := answer(1, "h1", github.ChecksPassing, mergerule.ReviewerAgent, false)
			a.base, a.Draft = "main", true
			h.app.keepAnswer(a)
			h.app.Router.OpenPulls(context.Background(), "acme/app") // the snapshot Stuck reads
			h.app.Router.WaitReads()
			st := route.Status{InFlight: []route.InFlight{{Source: "PR #1", PR: 1}}}
			if tc.agent {
				st.Running = []route.RunningAgent{{PR: 1, Role: string(launcher.RoleBuilder)}}
			}
			var got []stuck.Item
			for _, it := range h.app.stuckNow(context.Background(), "acme/app", st, nil) {
				if it.Kind == stuck.AbandonedDraft {
					got = append(got, it)
				}
			}
			if tc.want != (len(got) == 1) || (tc.want && (got[0].Ref != "PR #1" || got[0].Since.IsZero() || got[0].Fix == "")) {
				t.Fatalf("items: %+v, want abandoned_draft: %v", got, tc.want)
			}
		})
	}
}

// Stuck says an approved pull request's branch couldn't be updated only when
// Mergepace gave up on it, not when the update worked or the head moved
// (#4285).
func TestStuckPRsApprovedBehindMainRefused(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		tried *branchTry
		want  bool
	}{
		{name: "refused", tried: &branchTry{n: 1, done: true, gaveUp: true, first: dispatchNow.Add(-4 * time.Hour)}, want: true},
		{name: "updated or already moved", tried: &branchTry{n: 1, done: true, first: dispatchNow.Add(-4 * time.Hour)}},
		{name: "never tried"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newDispatchHost(t)
			h.set(func() { h.pulls = []string{agentPull(1, "h1", -time.Hour)} })
			a := answer(1, "h1", github.ChecksPassing, mergerule.AgentMerges, true)
			a.base, a.allowedAt = "main", dispatchNow.Add(-5*time.Hour)
			h.app.keepAnswer(a)
			if tc.tried != nil {
				h.app.branchTried = newBranchTried()
				h.app.branchTried.Put("acme/app#1@h1", *tc.tried)
			}
			st := route.Status{InFlight: []route.InFlight{{Source: "PR #1", PR: 1}}}
			var got []stuck.Item
			for _, it := range h.app.stuckNow(context.Background(), "acme/app", st, nil) {
				if strings.Contains(it.Why, "couldn't merge it into the branch") {
					got = append(got, it)
				}
			}
			if tc.want != (len(got) == 1) || (tc.want && (got[0].Kind != stuck.ApprovedNotMerged || !strings.Contains(got[0].Fix, "A builder is started"))) {
				t.Fatalf("items: %+v, want the hold: %v", got, tc.want)
			}
		})
	}
}

// A 403 on Update branch (the App lacks Contents: Read and write) makes the
// hold name that permission and docs/github-app.md, with a builder's words
// only while conflicts are on; any other refusal keeps the generic words
// (#4497).
func TestStuckPRsApprovedBehindMainNoPermission(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		noPerm    bool
		conflicts string
	}{
		{"403, builders on", true, "on"},
		{"403, builders off", true, "off"},
		{"422, builders on", false, "on"},
		{"422, builders off", false, "off"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newDispatchHost(t)
			h.set(func() { h.pulls = []string{agentPull(1, "h1", -time.Hour)} })
			h.app.Router.Config.Conflicts = tc.conflicts
			a := answer(1, "h1", github.ChecksPassing, mergerule.AgentMerges, true)
			a.base, a.allowedAt = "main", dispatchNow.Add(-5*time.Hour)
			h.app.keepAnswer(a)
			h.app.branchTried = newBranchTried()
			h.app.branchTried.Put("acme/app#1@h1", branchTry{n: 1, done: true, gaveUp: true, noPerm: tc.noPerm, first: dispatchNow.Add(-4 * time.Hour)})
			st := route.Status{InFlight: []route.InFlight{{Source: "PR #1", PR: 1}}}
			var got []stuck.Item
			for _, it := range h.app.stuckNow(context.Background(), "acme/app", st, nil) {
				if it.Kind == stuck.ApprovedNotMerged {
					got = append(got, it)
				}
			}
			if len(got) != 1 {
				t.Fatalf("items: %+v, want the hold", got)
			}
			why, fix := got[0].Why, got[0].Fix
			if has := strings.Contains(why, "Contents: Read and write"); has != tc.noPerm {
				t.Errorf("why %q names the permission: %v, want %v", why, has, tc.noPerm)
			}
			if has := strings.Contains(fix, "Contents: Read and write") && strings.Contains(fix, "docs/github-app.md"); has != tc.noPerm {
				t.Errorf("fix %q names the permission and docs: %v, want %v", fix, has, tc.noPerm)
			}
			if !tc.noPerm && !strings.Contains(why, "couldn't merge it into the branch") {
				t.Errorf("why %q lost the generic words", why)
			}
			if builder := strings.Contains(fix, "a builder is started") || strings.Contains(fix, "A builder is started"); builder != (tc.conflicts == "on") {
				t.Errorf("fix %q mentions a builder: %v, want %v", fix, builder, tc.conflicts == "on")
			}
		})
	}
}

// With conflicts off no builder is started, so Stuck lists the quiet draft
// with a fix for a person, and the refused branch update with Update branch
// instead of a builder (#4285).
func TestStuckPRsAbandonedNoBuilderWhenConflictsOff(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	h.set(func() { h.pulls = []string{draftPull(1, "h1", 3*time.Hour), agentPull(2, "h2", -time.Hour)} })
	h.app.Router.Config.Conflicts = "off"
	a := answer(1, "h1", github.ChecksPassing, mergerule.ReviewerAgent, false)
	a.base, a.Draft = "main", true
	h.app.keepAnswer(a)
	b := answer(2, "h2", github.ChecksPassing, mergerule.AgentMerges, true)
	b.base, b.allowedAt = "main", dispatchNow.Add(-5*time.Hour)
	h.app.keepAnswer(b)
	h.app.branchTried = newBranchTried()
	h.app.branchTried.Put("acme/app#2@h2", branchTry{n: 1, done: true, gaveUp: true, first: dispatchNow.Add(-4 * time.Hour)})
	h.app.Router.OpenPulls(context.Background(), "acme/app")
	h.app.Router.WaitReads()
	status := route.Status{InFlight: []route.InFlight{{Source: "PR #1", PR: 1}, {Source: "PR #2", PR: 2}}}
	seen := 0
	for _, it := range h.app.stuckNow(context.Background(), "acme/app", status, nil) {
		switch {
		case it.Kind == stuck.AbandonedDraft:
			seen++
			if strings.Contains(it.Fix, "starts a builder to continue") || !strings.Contains(it.Fix, "conflicts are off") {
				t.Errorf("draft fix %q", it.Fix)
			}
		case strings.Contains(it.Why, "couldn't merge it into the branch"):
			seen++
			if strings.Contains(it.Fix, "A builder is started") {
				t.Errorf("hold fix %q", it.Fix)
			}
		}
	}
	if seen != 2 {
		t.Fatalf("saw %d of the two items", seen)
	}
}
