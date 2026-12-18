package stats

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mergepace/mergepace/internal/integration"
)

// ctxStore tells which context the worker reads the database with.
type ctxStore struct {
	*fakeStore
	got chan context.Context
}

func (c ctxStore) EventRepos(ctx context.Context, since time.Time) ([]string, error) {
	select {
	case c.got <- ctx:
	default:
	}
	return c.fakeStore.EventRepos(ctx, since)
}

// The worker's reads of the git host are named "stats" and run at
// Background priority (#3502).
func TestRunCallsAreBackground(t *testing.T) {
	t.Parallel()
	f := &fakeStore{}
	w, _ := newWorker(f)
	cs := ctxStore{fakeStore: f, got: make(chan context.Context, 1)}
	w.Store = cs
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); w.Run(ctx) }()
	got := <-cs.got
	cancel()
	<-done
	if c, p := integration.CallerOf(got), integration.PriorityOf(got); c != "stats" || p != integration.Background {
		t.Fatalf("the worker ran as %q at priority %v, want \"stats\" at Background", c, p)
	}
}

func TestRequestsModeRunStartsNothingAndStopsWithItsContext(t *testing.T) {
	t.Parallel()
	f := &fakeStore{known: []string{"acme/a"}}
	w, _ := newWorker(f)
	w.Requests = true
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()
	cancel()
	<-done
	if got := f.savedRepos(); len(got) != 0 {
		t.Fatalf("Run refreshed %v in requests mode, want nothing", got)
	}
}

func TestRepoJobRefreshesOnlyWhenRunAtItsPace(t *testing.T) {
	t.Parallel()
	f := &fakeStore{known: []string{"acme/a", "acme/b"}, active: []string{"acme/b"}}
	w, clock := newWorker(f) // the fake clock never moves
	w.Requests = true
	ctx := context.Background()
	repos, err := w.JobRepos(ctx)
	if err != nil || !slices.Equal(repos, []string{"acme/a", "acme/b"}) {
		t.Fatalf("JobRepos = %v, %v", repos, err)
	}
	if got := f.savedRepos(); len(got) != 0 {
		t.Fatalf("listing the repositories refreshed %v", got)
	}
	nextB, err := w.RepoRun(ctx, "acme/b", *clock)
	if err != nil || !nextB.Equal(wnow.Add(ActiveEvery)) {
		t.Fatalf("active repository: next %v, err %v; want +%v", nextB, err, ActiveEvery)
	}
	nextA, err := w.RepoRun(ctx, "acme/a", *clock)
	if err != nil || !nextA.Equal(wnow.Add(QuietEvery)) {
		t.Fatalf("quiet repository: next %v, err %v; want +%v", nextA, err, QuietEvery)
	}
	if got := f.savedRepos(); !slices.Equal(got, []string{"acme/b", "acme/a"}) {
		t.Fatalf("refreshed %v, want each run once, in order", got)
	}
}

func TestRepoJobHeldLockIsTriedAgainAfterTheGap(t *testing.T) {
	t.Parallel()
	f := &fakeStore{known: []string{"acme/a"}, locked: map[string]bool{"acme/a": true}}
	w, clock := newWorker(f)
	w.Requests = true
	next, err := w.RepoRun(context.Background(), "acme/a", *clock)
	if err != nil || !next.Equal(wnow.Add(KickGap)) {
		t.Fatalf("held lock: next %v, err %v; want +%v", next, err, KickGap)
	}
	if got := f.savedRepos(); len(got) != 0 {
		t.Fatalf("refreshed %v while another copy held the lock", got)
	}
}

func TestRepoJobFailureBacksOffAndReturnsTheError(t *testing.T) {
	t.Parallel()
	f := &fakeStore{known: []string{"acme/a"}, failSave: errors.New("boom")}
	w, clock := newWorker(f)
	w.Requests = true
	w.Log = func(string, ...any) {}
	var gaps []time.Duration
	for range 3 {
		next, err := w.RepoRun(context.Background(), "acme/a", *clock)
		if err == nil {
			t.Fatal("a failed refresh returned no error")
		}
		gaps = append(gaps, next.Sub(*clock))
	}
	if gaps[2] <= gaps[0] {
		t.Fatalf("gaps %v: want them to grow after repeated failures", gaps)
	}
}

func TestRepoJobIsOneAtATimePerRepository(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := &fakeStore{known: []string{"acme/a"}, gate: make(chan struct{})}
		w, clock := newWorker(f)
		w.Requests = true
		first := make(chan struct{})
		go func() { w.RepoRun(context.Background(), "acme/a", *clock); close(first) }()
		synctest.Wait() // the first run is inside its read
		next, err := w.RepoRun(context.Background(), "acme/a", *clock)
		if err != nil || !next.Equal(wnow.Add(KickGap)) {
			t.Fatalf("second run: next %v, err %v; want it to wait +%v", next, err, KickGap)
		}
		close(f.gate)
		<-first
		if f.most != 1 {
			t.Fatalf("%d refreshes at once, want 1", f.most)
		}
	})
}

func TestKickTellsOnKick(t *testing.T) {
	t.Parallel()
	w := &Worker{}
	var got []string
	w.OnKick = func(r string) { got = append(got, r) }
	w.Kick(" Acme/A ")
	w.Kick("")
	if !slices.Equal(got, []string{"acme/a"}) {
		t.Fatalf("OnKick got %v, want [acme/a]", got)
	}
}

func TestUpkeepJobRunsHookAndDeletesWhenRun(t *testing.T) {
	t.Parallel()
	f := &fakeStore{}
	w, clock := newWorker(f)
	w.Requests = true
	hooks := 0
	w.Hook = func() { hooks++ }
	next, err := w.UpkeepRun(context.Background(), "", *clock)
	if err != nil || !next.Equal(wnow.Add(HookEvery)) {
		t.Fatalf("next %v, err %v; want +%v", next, err, HookEvery)
	}
	if hooks != 1 || f.deletes != 1 {
		t.Fatalf("hook ran %d times and deleted %d times, want once each", hooks, f.deletes)
	}
}
