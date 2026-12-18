package web

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/dispatch"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/launcher"
)

// followUpPullsFake lists the pull requests with open follow-ups as
// store.DB.FollowUpPulls does; its launchers are a fakeLaunchers.
type followUpPullsFake struct {
	*fakeLaunchers
	prs  []int
	fail error
}

func (f *followUpPullsFake) FollowUpPulls(_ context.Context, repo string, limit int) ([]int, error) {
	if f.fail != nil {
		return nil, f.fail
	}
	return f.prs[:min(len(f.prs), limit)], nil
}

// followUpsHost is a dispatch host whose planner is at level, with pull
// requests 5 (merged 2 hours ago), 6 (closed without merging) and 7
// (merged 3 days ago, with a follow-up start since) keeping open
// follow-ups.
func followUpsHost(t *testing.T, level string) (*dispatchHost, *followUpPullsFake) {
	t.Helper()
	h := newDispatchHost(t)
	now := h.clock()
	fake := &followUpPullsFake{fakeLaunchers: &fakeLaunchers{saved: map[string]launcher.Launcher{}}, prs: []int{7, 6, 5}}
	fake.starts = []launcher.Start{
		{ID: "s-fu7", Repo: "acme/app", Role: launcher.RolePlanner, Rule: string(dispatch.RuleFollowUps), Task: "#7", Head: "#7", At: now.Add(-70 * time.Hour)},
		// A question start on the same number isn't a follow-up start.
		{ID: "s-q5", Repo: "acme/app", Role: launcher.RolePlanner, Rule: string(dispatch.RulePlanner), Task: "#5", Head: "#5", At: now.Add(-50 * time.Hour)},
	}
	h.app.Launch.Store = fake
	h.issues = []string{`{"number":71,"title":"Task a","body":"Paths: a/**","labels":[{"name":"agent-ready"}]}`, `{"number":72,"title":"Task b","body":"Paths: b/**","labels":[{"name":"agent-ready"}]}`, `{"number":73,"title":"Task c","body":"Paths: c/**","labels":[{"name":"agent-ready"}]}`} // free tasks: no runway start
	h.app.Router.ConfigFor = func(string) (config.Config, error) {
		c := config.Default()
		c.Planner = level
		return c, nil
	}
	h.app.Events.Add(events.Event{At: now.Add(-72 * time.Hour), Repo: "acme/app", Kind: events.PRMerged, PR: 7})
	h.app.Events.Add(events.Event{At: now.Add(-3 * time.Hour), Repo: "acme/app", Kind: events.PRClosed, PR: 6})
	h.app.Events.Add(events.Event{At: now.Add(-2 * time.Hour), Repo: "acme/app", Kind: events.PRMerged, PR: 5})
	// A merge with no open follow-ups waits for nothing.
	h.app.Events.Add(events.Event{At: now.Add(-time.Hour), Repo: "acme/app", Kind: events.PRMerged, PR: 9})
	return h, fake
}

// At Everything the dispatcher reads the merged pull requests with open
// follow-ups, with when each merged, and the follow-up starts since the
// oldest merged, so a restart never starts a second planner for one
// (#2497). Below Everything nothing is read.
func TestRepoFactsMergedFollowUps(t *testing.T) {
	t.Parallel()
	h, _ := followUpsHost(t, config.PlannerAll)
	now := h.clock()
	f := h.facts(t)
	want := []dispatch.PlannerQuestion{{Ref: "#7", At: now.Add(-72 * time.Hour)}, {Ref: "#5", At: now.Add(-2 * time.Hour)}}
	if !slices.EqualFunc(f.FollowUps, want, func(a, b dispatch.PlannerQuestion) bool { return a.Ref == b.Ref && a.At.Equal(b.At) }) {
		t.Fatalf("follow-ups = %+v, want %+v", f.FollowUps, want)
	}
	if f.FollowUpsUnread {
		t.Error("follow-ups read, but marked unread")
	}
	if len(f.FollowUpStarts) != 1 || f.FollowUpStarts[0].Task != "#7" || f.FollowUpStarts[0].Rule != dispatch.RuleFollowUps || !f.FollowUpStartsFrom.Equal(now.Add(-72*time.Hour)) {
		t.Fatalf("follow-up starts = %+v from %v", f.FollowUpStarts, f.FollowUpStartsFrom)
	}
	// Decided on these facts: #5 gets the start, #7 already had one.
	d := dispatch.Decide(dispatch.Facts{Now: now, RepoFacts: f, StartFacts: dispatch.StartFacts{
		Budget: 10, Launchers: map[dispatch.Role]int{dispatch.RolePlanner: 1},
	}})
	var got []string
	for _, s := range d.Starts {
		if s.Rule == dispatch.RuleFollowUps {
			got = append(got, s.Task)
		}
	}
	if !slices.Equal(got, []string{"#5"}) {
		t.Errorf("follow-up starts made = %v (held %+v), want [#5]", got, d.Held)
	}

	for _, level := range []string{config.PlannerOff, config.PlannerQuestions, config.PlannerQuestionsAndPlans} {
		h, _ := followUpsHost(t, level)
		if f := h.facts(t); len(f.FollowUps) != 0 || f.FollowUpsUnread || len(f.FollowUpStarts) != 0 {
			t.Errorf("%s: follow-ups read: %+v", level, f.FollowUps)
		}
	}
}

// A list Mergepace can't read is unread (the dispatcher then holds and
// starts nothing for follow-ups); without a database none are kept, so none
// waits.
func TestRepoFactsMergedFollowUpsUnread(t *testing.T) {
	t.Parallel()
	h, fake := followUpsHost(t, config.PlannerAll)
	fake.fail = errors.New("database down")
	f := h.facts(t)
	if !f.FollowUpsUnread || len(f.FollowUps) != 0 {
		t.Fatalf("unreadable follow-ups: unread %v, list %+v", f.FollowUpsUnread, f.FollowUps)
	}
	d := dispatch.Decide(dispatch.Facts{Now: h.clock(), RepoFacts: f, StartFacts: dispatch.StartFacts{
		Budget: 10, Launchers: map[dispatch.Role]int{dispatch.RolePlanner: 1},
	}})
	for _, s := range d.Starts {
		if s.Rule == dispatch.RuleFollowUps {
			t.Errorf("follow-up start made from an unread list: %+v", s)
		}
	}

	fake.fail = ErrNoDatabase
	if f := h.facts(t); f.FollowUpsUnread || len(f.FollowUps) != 0 {
		t.Errorf("no database: unread %v, list %+v", f.FollowUpsUnread, f.FollowUps)
	}
	h.app.Launch.Store = fake.fakeLaunchers // a store that keeps no follow-ups
	if f := h.facts(t); f.FollowUpsUnread || len(f.FollowUps) != 0 {
		t.Errorf("no follow-ups store: unread %v, list %+v", f.FollowUpsUnread, f.FollowUps)
	}
}
