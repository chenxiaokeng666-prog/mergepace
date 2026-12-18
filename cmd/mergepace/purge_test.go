package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/store"
)

type fakePurger struct {
	left   []int64 // what each call reports, then 0
	err    error
	calls  int
	broken []string   // project IDs that fail every time they're tried
	skips  [][]string // the skip list of each call
}

func (f *fakePurger) DeleteOldProjects(_ context.Context, skip []string) (int64, []store.PurgeFailure, error) {
	f.calls++
	f.skips = append(f.skips, slices.Clone(skip))
	if f.err != nil {
		return 0, nil, f.err
	}
	var failed []store.PurgeFailure
	for _, id := range f.broken {
		if !slices.Contains(skip, id) {
			failed = append(failed, store.PurgeFailure{ID: id, Name: "Project " + id, Err: errors.New("constraint broken")})
		}
	}
	if len(f.left) == 0 {
		return 0, failed, nil
	}
	n := f.left[0]
	f.left = f.left[1:]
	return n, failed, nil
}

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// One run calls until the store reports 0, stops at an error, and stops
// at maxPurgeRounds so a long backlog is spread over runs.
func TestProjectPurgeOnce(t *testing.T) {
	ctx := context.Background()
	f := &fakePurger{left: []int64{500, 500, 3}}
	p := newProjectPurge(func() projectPurger { return f }, quietLog())
	if n := p.once(ctx); n != 1003 || f.calls != 4 {
		t.Fatalf("removed %d in %d calls; want 1003 in 4", n, f.calls)
	}
	f = &fakePurger{err: errors.New("down")}
	if n := p.once(ctx); n != 0 || f.calls != 1 {
		t.Fatalf("on error: removed %d in %d calls; want 0 in 1", n, f.calls)
	}
	f = &fakePurger{}
	for range maxPurgeRounds + 5 {
		f.left = append(f.left, 500)
	}
	if n := p.once(ctx); f.calls != maxPurgeRounds || n != 500*maxPurgeRounds {
		t.Fatalf("backlog: removed %d in %d calls; want at most %d calls", n, f.calls, maxPurgeRounds)
	}
	none := newProjectPurge(func() projectPurger { return nil }, quietLog())
	if n := none.once(ctx); n != 0 {
		t.Fatalf("without a database: removed %d", n)
	}
}

// A project that keeps failing is logged and skipped, and the others are
// still removed, in this run and the next.
func TestProjectPurgeOnceSkipsFailures(t *testing.T) {
	ctx := context.Background()
	var logged bytes.Buffer
	f := &fakePurger{left: []int64{500, 500, 2}, broken: []string{"p1", "p2"}}
	p := newProjectPurge(func() projectPurger { return f }, slog.New(slog.NewTextHandler(&logged, nil)))
	if n := p.once(ctx); n != 1002 || f.calls != 4 {
		t.Fatalf("removed %d in %d calls; want 1002 in 4", n, f.calls)
	}
	if len(f.skips[0]) != 0 || !slices.Equal(f.skips[1], []string{"p1", "p2"}) || !slices.Equal(f.skips[3], []string{"p1", "p2"}) {
		t.Fatalf("skip lists = %v, want none, then p1 and p2", f.skips)
	}
	out := logged.String()
	for _, want := range []string{"id=p1", "id=p2", `project="Project p1"`, "constraint broken", "count=1002"} {
		if !strings.Contains(out, want) {
			t.Fatalf("log = %q, want %q in it", out, want)
		}
	}
	if c := strings.Count(out, "couldn't remove"); c != 2 {
		t.Fatalf("logged %d failures, want each once: %q", c, out)
	}
	// Only failures in a batch: the run still goes on past them.
	f = &fakePurger{left: []int64{0, 7}, broken: []string{"p1"}}
	if n := p.once(ctx); n != 7 || f.calls != 3 {
		t.Fatalf("after a batch of failures: removed %d in %d calls; want 7 in 3", n, f.calls)
	}
	// The next run tries them again.
	f.calls, f.skips = 0, nil
	p.once(ctx)
	if len(f.skips) == 0 || len(f.skips[0]) != 0 {
		t.Fatalf("next run skip lists = %v, want none at first", f.skips)
	}
	// With failures, a long backlog is still spread over runs.
	f = &fakePurger{broken: []string{"x"}}
	for range maxPurgeRounds + 5 {
		f.left = append(f.left, 1)
	}
	p.once(ctx)
	if f.calls != maxPurgeRounds {
		t.Fatalf("calls = %d, want at most %d", f.calls, maxPurgeRounds)
	}
}

// The first run waits a random time within one period, later runs half a
// period plus a random time within one, so copies started together spread
// out; it stops when ctx ends.
func TestProjectPurgeRunJitter(t *testing.T) {
	ctx := context.Background()
	f := &fakePurger{left: []int64{1}}
	var asked, slept []time.Duration
	p := newProjectPurge(func() projectPurger { return f }, quietLog())
	p.every = time.Hour
	p.wait = func(d time.Duration) time.Duration { asked = append(asked, d); return d / 4 }
	p.sleep = func(_ context.Context, d time.Duration) bool {
		slept = append(slept, d)
		return len(slept) <= 2 // two runs, then ctx "ends"
	}
	p.run(ctx)
	want := []time.Duration{15 * time.Minute, 45 * time.Minute, 45 * time.Minute}
	if len(slept) != len(want) {
		t.Fatalf("slept %v, want %v", slept, want)
	}
	for i := range want {
		if slept[i] != want[i] || asked[i] != time.Hour {
			t.Fatalf("slept %v (jitter asked %v), want %v", slept, asked, want)
		}
	}
	if f.calls != 3 { // run 1: 1 then 0; run 2: 0
		t.Fatalf("calls = %d, want 3", f.calls)
	}
	// The real jitter stays within its period.
	for range 100 {
		if d := jitter(time.Hour); d < 0 || d > time.Hour {
			t.Fatalf("jitter = %v, outside 0..1h", d)
		}
	}
}

// repeat waits a random time within the first period, then half to one
// and a half periods between runs, and stops when the sleep is cut short.
func TestRepeatSpreadsRuns(t *testing.T) {
	t.Parallel()
	var slept []time.Duration
	runs := 0
	sleep := func(_ context.Context, d time.Duration) bool {
		slept = append(slept, d)
		return len(slept) <= 3
	}
	wait := func(d time.Duration) time.Duration { return d / 4 }
	repeat(context.Background(), "test", time.Hour, wait, sleep, func(context.Context) { runs++ })
	want := []time.Duration{15 * time.Minute, 45 * time.Minute, 45 * time.Minute, 45 * time.Minute}
	if runs != 3 || !slices.Equal(slept, want) {
		t.Fatalf("runs %d, waits %v; want 3 runs, waits %v", runs, slept, want)
	}
}

// A deletion that is due starts within minutes, on its own.
func TestOrgDeleteEverySoon(t *testing.T) {
	t.Parallel()
	if orgDeleteEvery <= 0 || orgDeleteEvery > 10*time.Minute {
		t.Fatalf("orgDeleteEvery is %v: a due deletion should start within minutes", orgDeleteEvery)
	}
}

// orgDeletes calls its deleteDue at each run, with the context it was
// given, until that context ends (#2182).
func TestOrgDeletesCallsDeleteDue(t *testing.T) {
	t.Parallel()
	type key struct{}
	ctx := context.WithValue(context.Background(), key{}, "run")
	var waits []time.Duration
	sleeps, calls := 0, 0
	sleep := func(_ context.Context, d time.Duration) bool {
		waits = append(waits, d)
		sleeps++
		return sleeps <= 2
	}
	wait := func(d time.Duration) time.Duration { return d / 2 }
	orgDeletesWith(func(c context.Context) {
		if c.Value(key{}) != "run" {
			t.Error("deleteDue got another context")
		}
		calls++
	}, wait, sleep)(ctx)
	if calls != 2 {
		t.Fatalf("deleteDue ran %d times, want 2", calls)
	}
	if waits[0] != orgDeleteEvery/2 {
		t.Errorf("first wait %v, want %v (within orgDeleteEvery)", waits[0], orgDeleteEvery/2)
	}
}

// orgPurger is a fakePurger that also deletes uninstalled organizations'
// settings.
type orgPurger struct {
	fakePurger
	orgs  []int64 // what each DeleteUninstalledOrgs call reports, then 0
	err   error
	calls int
	at    []time.Time
}

func (f *orgPurger) DeleteUninstalledOrgs(_ context.Context, now time.Time) (int64, error) {
	f.calls++
	f.at = append(f.at, now)
	if f.err != nil {
		return 0, f.err
	}
	if len(f.orgs) == 0 {
		return 0, nil
	}
	n := f.orgs[0]
	f.orgs = f.orgs[1:]
	return n, nil
}

// Each run also deletes the settings of organizations uninstalled more
// than 30 days ago, at the purge's time, until none is left, logging how
// many; a failure is logged and tried again at the next run.
func TestProjectPurgeOnceDeletesUninstalledOrgs(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	var buf bytes.Buffer
	f := &orgPurger{orgs: []int64{100, 4}}
	p := newProjectPurge(func() projectPurger { return f }, slog.New(slog.NewTextHandler(&buf, nil)))
	p.now = func() time.Time { return now }
	p.once(ctx)
	if f.calls != 3 || !f.at[0].Equal(now) {
		t.Fatalf("%d calls at %v; want 3 at %v", f.calls, f.at, now)
	}
	if !strings.Contains(buf.String(), "count=104") {
		t.Errorf("log = %q, want the count", buf.String())
	}
	buf.Reset()
	f = &orgPurger{err: errors.New("down")}
	p.once(ctx)
	if f.calls != 1 || !strings.Contains(buf.String(), "trying again at the next run") {
		t.Errorf("on error: %d calls, log %q", f.calls, buf.String())
	}
	// A store that can't delete them purges projects only.
	plain := &fakePurger{}
	p = newProjectPurge(func() projectPurger { return plain }, quietLog())
	p.once(ctx)
	if plain.calls != 1 {
		t.Errorf("plain store: %d calls", plain.calls)
	}
}
