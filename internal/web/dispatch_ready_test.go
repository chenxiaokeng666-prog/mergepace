package web

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/dispatch"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/route"
)

// Free tasks that share a file can only be claimed one at a time: the
// dispatcher is told of one, so it starts one builder, not two (#3981).
func TestRepoFactsCountsOnlyFreeTasksThatCanBeClaimedTogether(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	h.set(func() {
		h.issues = []string{
			`{"number":7,"title":"Add a thing","body":"Paths: internal/shared/a.go","html_url":"https://x/7","labels":[{"name":"agent-ready"}]}`,
			`{"number":8,"title":"Change it","body":"Paths: internal/shared/a.go","html_url":"https://x/8","labels":[{"name":"agent-ready"}]}`,
		}
	})
	rf := h.facts(t)
	if !rf.FreeTask || rf.FreeTasks != 1 || rf.FreeTiers[dispatch.TierStandard] != 1 {
		t.Fatalf("two free tasks sharing a file: FreeTask %v, FreeTasks %d, tiers %v; want 1 free, 1 standard", rf.FreeTask, rf.FreeTasks, rf.FreeTiers)
	}
}

// With only strong tasks free, the dispatcher's start is a strong one and
// no light builder is counted (#3981).
func TestRepoFactsOnlyStrongTasksFreeCountsStrongOnly(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	h.set(func() {
		h.issues = []string{
			`{"number":7,"title":"Add a thing","body":"Paths: internal/thing/a.go","html_url":"https://x/7","labels":[{"name":"agent-ready"},{"name":"agent-strong"}]}`,
		}
	})
	rf := h.facts(t)
	if rf.FreeTasks != 1 || rf.FreeTaskTier != dispatch.TierStrong || rf.FreeTiers[dispatch.TierStrong] != 1 || rf.FreeTiers[dispatch.TierLight] != 0 {
		t.Fatalf("one strong task: FreeTasks %d, tier %q, tiers %v", rf.FreeTasks, rf.FreeTaskTier, rf.FreeTiers)
	}
}

// #4089: the starts the page and the preview count carry the tier saved
// with each start, as the dispatcher's do; one saved without a tier has
// none, so it still counts against every tier.
func TestStartsCarryTheWorkTier(t *testing.T) {
	t.Parallel()

	app, now := handoutApp(t)
	fake := app.Launch.Store.(*fakeLaunchers)
	fake.starts = append(fake.starts,
		launcher.Start{ID: "s-00000000e1", Repo: "acme/app", Role: launcher.RoleBuilder, Rule: "new_work", At: now.Add(-2 * time.Minute), Result: launcher.ResultSent, WorkTier: "light"},
		launcher.Start{ID: "s-00000000e2", Repo: "acme/app", Role: launcher.RoleBuilder, Rule: "new_work", At: now.Add(-2 * time.Minute), Result: launcher.ResultSent})
	want := map[string]dispatch.Tier{"s-00000000e1": dispatch.TierLight, "s-00000000e2": ""}
	check := func(what string, starts []dispatch.Start) {
		t.Helper()
		seen := 0
		for _, d := range starts {
			if w, ok := want[d.ID]; ok {
				seen++
				if d.Tier != w {
					t.Errorf("%s: %s has tier %q, want %q", what, d.ID, d.Tier, w)
				}
			}
		}
		if seen != len(want) {
			t.Fatalf("%s: %d of the starts, want %d: %+v", what, seen, len(want), starts)
		}
	}
	check("preview", app.previewStarts("acme/app", fake.starts))
	_, starts, ok := app.recentStarts(context.Background(), "acme/app")
	if !ok {
		t.Fatal("couldn't read the starts")
	}
	check("page", starts)
}

// webStartHolds is a route.StartHoldStore in memory.
type webStartHolds struct {
	mu    sync.Mutex
	holds []route.StartHold
}

func (f *webStartHolds) SaveStartHold(_ context.Context, _ string, h route.StartHold, now time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, o := range f.holds {
		if o.Until.After(now) && (o.Task == h.Task || o.Start == h.Start) {
			return false, nil
		}
	}
	f.holds = append(f.holds, h)
	return true, nil
}

func (f *webStartHolds) StartHolds(_ context.Context, _ string, now time.Time) ([]route.StartHold, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []route.StartHold
	for _, h := range f.holds {
		if h.Until.After(now) {
			out = append(out, h)
		}
	}
	return out, nil
}

func (f *webStartHolds) EndStartHold(_ context.Context, _, start string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, h := range f.holds {
		if h.Start == start {
			f.holds = append(f.holds[:i], f.holds[i+1:]...)
			break
		}
	}
	return nil
}

// A builder start for new work the dispatcher saves gets the free task the
// queue counted held for it, of its own tier (#5876): another agent asking
// first gets the next one, the start's own next_task gets the held one.
// Other starts hold nothing.
func TestHoldStartTaskHoldsTheCountedTask(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	h.set(func() {
		h.issues = []string{
			`{"number":7,"title":"Add a thing","body":"Paths: internal/one/a.go","html_url":"https://x/7","labels":[{"name":"agent-ready"},{"name":"agent-strong"}]}`,
			`{"number":8,"title":"Change it","body":"Paths: internal/two/a.go","html_url":"https://x/8","labels":[{"name":"agent-ready"}]}`,
			`{"number":9,"title":"And this","body":"Paths: internal/three/a.go","html_url":"https://x/9","labels":[{"name":"agent-ready"}]}`,
		}
	})
	h.set(func() {
		// Each task is read again right before it goes out.
		for _, n := range []string{"8", "9"} {
			h.extra["/repos/acme/app/issues/"+n] = `{"number":` + n + `,"state":"open","labels":[{"name":"agent-ready"}]}`
		}
	})
	holds := &webStartHolds{}
	h.app.Router.StartHolds = holds
	ctx := context.Background()
	now := h.clock()
	for _, st := range []launcher.Start{
		{ID: "s-00000000r1", Repo: "acme/app", Role: launcher.RoleReviewer, Rule: "review", At: now},
		{ID: "s-00000000c1", Repo: "acme/app", Role: launcher.RoleBuilder, Rule: "changes", At: now, WorkTier: "standard"},
	} {
		h.app.HoldStartTask(ctx, st)
	}
	if len(holds.holds) != 0 {
		t.Fatalf("starts that aren't for new work held %+v", holds.holds)
	}
	h.app.HoldStartTask(ctx, launcher.Start{ID: "s-00000000b1", Repo: "acme/app", Role: launcher.RoleBuilder, Rule: "new_work", At: now, WorkTier: "standard"})
	if len(holds.holds) != 1 || holds.holds[0].Task != "#8" || holds.holds[0].Start != "s-00000000b1" || !holds.holds[0].Until.Equal(now.Add(route.StartHoldFor)) {
		t.Fatalf("holds %+v, want #8 for s-00000000b1 until the call-in window ends", holds.holds)
	}

	std := route.WithMaxTier(ctx, route.TierStandard)
	other, err := h.app.Router.Next(std, "acme/app", "builder-x")
	if err != nil || other.Task == nil || other.Task.Ref != "#9" {
		t.Fatalf("another agent asking first: %+v, %v; want #9", other, err)
	}
	got, err := h.app.Router.Next(std, "acme/app", "builder-a-s-00000000b1")
	if err != nil || got.Task == nil || got.Task.Ref != "#8" {
		t.Fatalf("the start: %+v, %v; want #8", got, err)
	}
	if len(holds.holds) != 0 {
		t.Fatalf("the start's next_task left its hold: %+v", holds.holds)
	}
}
