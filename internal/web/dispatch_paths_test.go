package web

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/launcher"
)

// plannerLaunchers is a launcher store with one planner launcher for acme/app.
func plannerLaunchers() *fakeLaunchers {
	return &fakeLaunchers{saved: map[string]launcher.Launcher{
		"p": {ID: "p", Repo: "acme/app", Role: launcher.RolePlanner, Roles: []launcher.Role{launcher.RolePlanner}},
	}}
}

func noPathsHost(t *testing.T) *dispatchHost {
	t.Helper()
	h := newDispatchHost(t)
	h.set(func() {
		h.issues = []string{`{"number":21,"title":"Write docs","body":"no files named","created_at":"` + dts(-10*time.Minute) + `","labels":[{"name":"agent-ready"}]}`}
	})
	return h
}

// A held task with no Paths is a fact for the planner: the planner at
// questions_and_plans and a planner launcher hold it, and Up next says the
// files are being worked out.
func TestRepoFactsPathsHeld(t *testing.T) {
	t.Parallel()
	h := noPathsHost(t)
	h.app.Launch.Store = plannerLaunchers()
	h.app.Router.PlannerCanStart = h.app.plannerCanStart
	h.app.Router.Config.Planner = "questions_and_plans"
	f := h.facts(t)
	if len(f.PathsHeld) != 1 || f.PathsHeld[0].Ref != "#21" || !f.PathsHeld[0].At.Equal(dispatchNow.Add(-10*time.Minute)) || f.PathsUnread {
		t.Fatalf("held = %+v, unread %v", f.PathsHeld, f.PathsUnread)
	}
	q, err := h.app.Router.Queue(context.Background(), "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if len(q.Tasks) != 1 || q.Tasks[0].WaitsFor != "Working out files for #21…" {
		t.Fatalf("queue = %+v", q.Tasks)
	}
}

// With the planner below questions_and_plans, or no planner launcher, or no
// way to read the launchers, nothing is held.
func TestRepoFactsPathsNotHeld(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		level    string
		store    func() *fakeLaunchers
		noLaunch bool
	}{
		{"planner off", "off", plannerLaunchers, false},
		{"questions only", "questions", plannerLaunchers, false},
		{"no planner launcher", "questions_and_plans", func() *fakeLaunchers { return &fakeLaunchers{saved: map[string]launcher.Launcher{}} }, false},
		{"launchers unreadable", "all", func() *fakeLaunchers { s := plannerLaunchers(); s.down = true; return s }, false},
		{"no launcher store", "all", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := noPathsHost(t)
			if tc.store != nil {
				h.app.Launch.Store = tc.store()
			}
			h.app.Router.PlannerCanStart = h.app.plannerCanStart
			h.app.Router.Config.Planner = tc.level
			if f := h.facts(t); len(f.PathsHeld) != 0 {
				t.Fatalf("held = %+v", f.PathsHeld)
			}
			if h.app.plannerCanStart(context.Background(), "acme/app") {
				t.Fatal("planner can start")
			}
		})
	}
}
