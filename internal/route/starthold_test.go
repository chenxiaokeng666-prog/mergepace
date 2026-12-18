package route

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/github"
)

// startHoldsFake is a StartHoldStore in memory, shared by routers as the
// database is by server copies.
type startHoldsFake struct {
	mu    sync.Mutex
	holds map[string]StartHold // by start
	err   error
	ended []string
}

func (f *startHoldsFake) SaveStartHold(_ context.Context, _ string, h StartHold, now time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return false, f.err
	}
	if f.holds == nil {
		f.holds = map[string]StartHold{}
	}
	for _, o := range f.holds {
		if o.Until.After(now) && (o.Task == h.Task || o.Start == h.Start) {
			return false, nil
		}
	}
	f.holds[h.Start] = h
	return true, nil
}

func (f *startHoldsFake) StartHolds(_ context.Context, _ string, now time.Time) ([]StartHold, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	var out []StartHold
	for _, h := range f.holds {
		if h.Until.After(now) {
			out = append(out, h)
		}
	}
	return out, nil
}

func (f *startHoldsFake) EndStartHold(_ context.Context, _, start string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.holds, start)
	f.ended = append(f.ended, start)
	return nil
}

// startHoldRouter is a router with four free tasks, #40 (the oldest)
// first; #43 shares #40's file, and #42 is strong. Its clock is *clock.
func startHoldRouter(t *testing.T, store StartHoldStore, clock *time.Time) *Router {
	t.Helper()
	f := &fake{
		issues: []github.Issue{
			{Number: 40, Title: "One", Body: "Paths: a/x.go", CreatedAt: now.Add(-4 * time.Minute)},
			{Number: 41, Title: "Two", Body: "Paths: b/x.go", CreatedAt: now.Add(-3 * time.Minute)},
			{Number: 42, Title: "Three", Body: "Paths: c/x.go", CreatedAt: now.Add(-2 * time.Minute), Labels: []github.Label{{Name: "agent-strong"}}},
			{Number: 43, Title: "Four", Body: "Paths: a/x.go", CreatedAt: now.Add(-time.Minute)},
		},
		recent: []github.PullRequest{merged(1), merged(1.5), merged(2)},
	}
	r := newRouter(t, f)
	r.Now = func() time.Time { return *clock }
	r.StartHolds = store
	r.Log = slog.New(slog.DiscardHandler)
	return r
}

func holdFor(t *testing.T, r *Router, start, tier string, at time.Time) string {
	t.Helper()
	task, err := r.HoldForStart(context.Background(), "acme/app", start, tier, at)
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func ref(res Result) string {
	if res.Task == nil {
		return ""
	}
	return res.Task.Ref
}

// A builder start gets the task held for it from its first next_task,
// even when another agent asks first: that one gets neither the held task
// nor one sharing its files. The start's next_task ends its hold.
func TestStartHoldTwoAgentsRace(t *testing.T) {
	t.Parallel()
	clock := now
	store := &startHoldsFake{}
	r := startHoldRouter(t, store, &clock)
	if got := holdFor(t, r, "s-aaaa1111", TierStandard, now); got != "#40" {
		t.Fatalf("held %q, want #40", got)
	}
	// A second start holds the next free task that shares no file.
	if got := holdFor(t, r, "s-bbbb2222", TierStandard, now); got != "#41" {
		t.Fatalf("second start held %q, want #41", got)
	}
	// Saved again for the same start: the same task, nothing new.
	if got := holdFor(t, r, "s-aaaa1111", TierStandard, now); got != "#40" {
		t.Fatalf("held again %q, want #40", got)
	}

	other, err := r.Next(WithMaxTier(context.Background(), TierStandard), "acme/app", "builder-x")
	if err != nil {
		t.Fatal(err)
	}
	if ref(other) != "" {
		t.Fatalf("standard agent: got %+v, want none (#40, #41 held, #42 strong, #43 shares #40's file)", other)
	}
	if !hasSkip(other.Skipped, "#43", SkipFiles) {
		t.Fatalf("other agent's skips %+v: want #43 held by #40's files", other.Skipped)
	}
	got := next(t, r, "builder-a-s-aaaa1111")
	if ref(got) != "#40" || got.Status != Assigned {
		t.Fatalf("start: got %+v, want #40", got)
	}
	if strings.Contains(got.Reason, "held for this run") {
		t.Fatalf("start got its task, but the reason says otherwise: %q", got.Reason)
	}
	store.mu.Lock()
	_, still := store.holds["s-aaaa1111"]
	store.mu.Unlock()
	if still {
		t.Fatal("the start's hold wasn't ended by its next_task")
	}
	if got := next(t, r, "octo/builder-b-s-bbbb2222"); ref(got) != "#41" {
		t.Fatalf("second start: got %+v, want #41", got)
	}
}

func hasSkip(list []Skip, task, kind string) bool {
	for _, s := range list {
		if s.Task == task && s.Kind == kind {
			return true
		}
	}
	return false
}

// A hold no start used ends with its window: the task is free again, and
// no hold is made for a start whose window is already over.
func TestStartHoldExpires(t *testing.T) {
	t.Parallel()
	clock := now
	store := &startHoldsFake{}
	r := startHoldRouter(t, store, &clock)
	if got := holdFor(t, r, "s-aaaa1111", TierStandard, now); got != "#40" {
		t.Fatalf("held %q", got)
	}
	clock = now.Add(StartHoldFor - time.Second)
	if got := next(t, r, "builder-x"); ref(got) == "#40" {
		t.Fatalf("inside the window: %+v", got)
	}
	r2 := startHoldRouter(t, store, &clock) // no claim from the call above
	clock = now.Add(StartHoldFor)
	if got := next(t, r2, "builder-y"); ref(got) != "#40" {
		t.Fatalf("after the window: got %+v, want #40", got)
	}
	if got := holdFor(t, startHoldRouter(t, &startHoldsFake{}, &clock), "s-cccc3333", TierStandard, now); got != "" {
		t.Fatalf("a start whose window is over held %q", got)
	}
}

// Holds are saved: a router started afresh on the same store (a restart,
// or another server copy) keeps them.
func TestStartHoldSurvivesRestart(t *testing.T) {
	t.Parallel()
	clock := now
	store := &startHoldsFake{}
	if got := holdFor(t, startHoldRouter(t, store, &clock), "s-aaaa1111", TierStandard, now); got != "#40" {
		t.Fatalf("held %q", got)
	}
	again := startHoldRouter(t, store, &clock)
	if got := next(t, again, "builder-x"); ref(got) == "#40" || ref(got) == "#43" {
		t.Fatalf("after a restart another agent got %+v", got)
	}
	if got := next(t, startHoldRouter(t, store, &clock), "builder-a-s-aaaa1111"); ref(got) != "#40" {
		t.Fatalf("after a restart the start got %+v, want #40", got)
	}
}

// A hold never skips a rule: a held task whose tier is above the run's, or
// that now waits for another task (After:), isn't handed out; the run is
// told why, gets the next free task, and the hold ends.
func TestStartHoldRulesStillApply(t *testing.T) {
	t.Parallel()
	clock := now

	// Tier: a strong task held for a light run.
	store := &startHoldsFake{holds: map[string]StartHold{"s-aaaa1111": {Start: "s-aaaa1111", Task: "#42", Until: now.Add(StartHoldFor)}}}
	r := startHoldRouter(t, store, &clock)
	res, err := r.Next(WithMaxTier(context.Background(), TierLight), "acme/app", "builder-a-s-aaaa1111")
	if err != nil {
		t.Fatal(err)
	}
	if ref(res) == "#42" {
		t.Fatalf("a light run got the strong task held for it: %+v", res)
	}
	if !strings.Contains(res.Reason, "The task held for this run, #42, can't be handed out now: needs a strong agent.") {
		t.Fatalf("reason %q doesn't say why", res.Reason)
	}
	if len(store.holds) != 0 {
		t.Fatalf("the hold wasn't ended: %+v", store.holds)
	}

	// After: #40 now waits for #41 (its text changed after it was held).
	store = &startHoldsFake{holds: map[string]StartHold{"s-aaaa1111": {Start: "s-aaaa1111", Task: "#40", Until: now.Add(StartHoldFor)}}}
	r = startHoldRouter(t, store, &clock)
	r.Src.(*fake).issues[0].Body = "Paths: a/x.go\nAfter: #41"
	res = next(t, r, "builder-a-s-aaaa1111")
	if ref(res) == "#40" {
		t.Fatalf("a task whose After: isn't done went out: %+v", res)
	}
	if !strings.Contains(res.Reason, "The task held for this run, #40, can't be handed out now: waits for #41") {
		t.Fatalf("reason %q doesn't say why", res.Reason)
	}

	// HoldForStart itself holds only a task that is free and of the
	// start's tier.
	store = &startHoldsFake{}
	r = startHoldRouter(t, store, &clock)
	r.Src.(*fake).issues[0].Body = "Paths: a/x.go\nAfter: #41"
	if got := holdFor(t, r, "s-dddd4444", TierStrong, now); got != "#42" {
		t.Fatalf("strong start held %q, want #42", got)
	}
	if got := holdFor(t, r, "s-eeee5555", TierLight, now); got != "" {
		t.Fatalf("light start held %q, want none (no light task)", got)
	}
	if got := holdFor(t, r, "s-ffff6666", TierStandard, now); got != "#41" {
		t.Fatalf("standard start held %q, want #41 (#40 waits for it)", got)
	}
}

// When the holds can't be read nothing is handed out (fail closed), and
// HoldForStart says so.
func TestStartHoldUnreadable(t *testing.T) {
	t.Parallel()
	clock := now
	store := &startHoldsFake{err: errors.New("db down")}
	r := startHoldRouter(t, store, &clock)
	res := next(t, r, "builder-x")
	if res.Status != Wait || res.Task != nil || res.Lease != nil {
		t.Fatalf("got %+v, want a wait", res)
	}
	if _, err := r.HoldForStart(context.Background(), "acme/app", "s-aaaa1111", TierStandard, now); err == nil {
		t.Fatal("HoldForStart: no error from a store that can't be read")
	}
	// Without a store nothing is held and next_task is as before.
	plain := startHoldRouter(t, nil, &clock)
	plain.StartHolds = nil
	if got := holdFor(t, plain, "s-aaaa1111", TierStandard, now); got != "" {
		t.Fatalf("held %q without a store", got)
	}
	if got := next(t, plain, "builder-x"); ref(got) != "#40" {
		t.Fatalf("without a store: %+v", got)
	}
}

// The queue counts a free task held for a live start apart (#6034): it
// stays in Ready, as the dispatcher's promised starts count it, but
// StartHeld names it so one more start isn't made for it.
func TestQueueCountsStartHeld(t *testing.T) {
	t.Parallel()
	clock := now
	store := &startHoldsFake{}
	r := startHoldRouter(t, store, &clock)
	q, err := r.Queue(context.Background(), "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if n := q.StartHeld[TierStandard] + q.StartHeld[TierStrong]; n != 0 {
		t.Fatalf("no start holds: StartHeld %v", q.StartHeld)
	}
	if held := holdFor(t, r, "s-aaaaaaaaaa", TierStandard, clock); held != "#40" {
		t.Fatalf("held %q", held)
	}
	q, err = r.Queue(context.Background(), "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if q.StartHeld[TierStandard] != 1 || q.StartHeld[TierStrong] != 0 {
		t.Fatalf("one standard task held: StartHeld %v", q.StartHeld)
	}
	// Unreadable holds: the queue fails closed.
	store.err = errors.New("db down")
	if _, err := r.Queue(context.Background(), "acme/app"); err == nil {
		t.Fatal("queue answered with unreadable start holds")
	}
}
