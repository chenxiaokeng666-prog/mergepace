package levels

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mergepace/mergepace/internal/integration"
)

// fakeRechecks is a RecheckQueue in memory, kept across Rechecker values
// (a restart of the server copy): rechecks queued at queued, taken ones
// leased until they are done.
type fakeRechecks struct {
	mu    sync.Mutex
	now   time.Time
	rows  []Recheck
	taken map[string]time.Time
	fail  error
	// renewed is each RenewRechecks call's keys.
	renewed chan []string
}

func (f *fakeRechecks) TakeRechecks(_ context.Context, age time.Duration, limit int) ([]Recheck, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return nil, f.fail
	}
	if f.taken == nil {
		f.taken = map[string]time.Time{}
	}
	var out []Recheck
	for _, r := range f.rows {
		if len(out) == limit {
			break
		}
		if f.now.Sub(r.Queued) < age || f.now.Before(f.taken[r.Key]) {
			continue
		}
		f.taken[r.Key] = f.now.Add(RecheckLease)
		out = append(out, r)
	}
	return out, nil
}

func (f *fakeRechecks) RenewRechecks(_ context.Context, list []Recheck) error {
	f.mu.Lock()
	var keys []string
	for _, r := range list {
		if i := slices.IndexFunc(f.rows, func(x Recheck) bool { return x.Key == r.Key && x.Version == r.Version }); i >= 0 {
			f.taken[r.Key] = f.now.Add(RecheckLease)
			keys = append(keys, r.Key)
		}
	}
	ch := f.renewed
	f.mu.Unlock()
	if ch != nil {
		select {
		case ch <- keys:
		default:
		}
	}
	return nil
}

func (f *fakeRechecks) add(r Recheck) {
	f.mu.Lock()
	f.rows = append(f.rows, r)
	f.mu.Unlock()
}

func (f *fakeRechecks) RecheckDone(_ context.Context, r Recheck) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows = slices.DeleteFunc(f.rows, func(x Recheck) bool { return x.Key == r.Key && x.Version <= r.Version })
	return nil
}

func (f *fakeRechecks) left() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.rows)
}

// rechecker is a Rechecker on q that records what it rechecked; failing
// makes the queueing of those repositories' pull requests fail.
func rechecker(q *fakeRechecks, failing map[string]bool) (*Rechecker, func() []string) {
	var mu sync.Mutex
	var done []string
	r := &Rechecker{
		Queue: func() RecheckQueue { return q },
		Scope: func(_ context.Context, rc Recheck) ([]string, error) { return []string{rc.Name}, nil },
		Hold:  func(context.Context, []string) error { return nil },
		Requeue: func(_ context.Context, repos []string) error {
			mu.Lock()
			defer mu.Unlock()
			for _, repo := range repos {
				if failing[repo] {
					return errors.New("not posted")
				}
			}
			done = append(done, repos...)
			return nil
		},
	}
	return r, func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(done) }
}

// The saving copy does its rechecks at once; another copy only takes them
// once they are RecheckGrace old.
func TestRecheckerSavingCopyFirst(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	q := &fakeRechecks{now: start, rows: []Recheck{{Kind: Repo, Key: "gh:1", Name: "acme/app", Version: 3, Queued: start}}}
	other, otherDone := rechecker(q, nil)
	if n := other.Once(context.Background(), RecheckGrace); n != 0 || len(otherDone()) != 0 {
		t.Fatalf("another copy took a recheck just queued: %d, %v", n, otherDone())
	}
	saving, done := rechecker(q, nil)
	if n := saving.Once(context.Background(), 0); n != 1 || !slices.Equal(done(), []string{"acme/app"}) || q.left() != 0 {
		t.Fatalf("saving copy: %d done, %v, %d left; want acme/app done", n, done(), q.left())
	}
}

// A recheck that fails stays queued, and after a restart (a new
// Rechecker on the same queue) it is done once its lease ends.
func TestRecheckerFailedStaysAfterRestart(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	q := &fakeRechecks{now: start, rows: []Recheck{
		{Kind: Repo, Key: "gh:1", Name: "acme/app", Version: 3, Queued: start},
		{Kind: Org, Key: "gh:50", Name: "acme", Version: 3, Queued: start},
	}}
	first, done := rechecker(q, map[string]bool{"acme/app": true})
	if n := first.Once(context.Background(), 0); n != 1 || !slices.Equal(done(), []string{"acme"}) || q.left() != 1 {
		t.Fatalf("first: %d done, %v, %d left; want only acme done", n, done(), q.left())
	}
	restarted, again := rechecker(q, nil)
	if n := restarted.Once(context.Background(), RecheckGrace); n != 0 {
		t.Fatalf("taken again within its lease: %d", n)
	}
	q.mu.Lock()
	q.now = start.Add(RecheckLease + time.Second)
	q.mu.Unlock()
	if n := restarted.Once(context.Background(), RecheckGrace); n != 1 || !slices.Equal(again(), []string{"acme/app"}) || q.left() != 0 {
		t.Fatalf("after a restart: %d done, %v, %d left; want acme/app done", n, again(), q.left())
	}
}

// Without a database, or while it can't be read, nothing is done and
// nothing is lost.
func TestRecheckerNoQueue(t *testing.T) {
	t.Parallel()
	r, done := rechecker(nil, nil)
	r.Queue = func() RecheckQueue { return nil }
	if n := r.Once(context.Background(), 0); n != 0 || len(done()) != 0 {
		t.Fatalf("no database: %d, %v", n, done())
	}
	q := &fakeRechecks{fail: errors.New("down"), rows: []Recheck{{Kind: Repo, Key: "gh:1", Name: "acme/app"}}}
	r2, done2 := rechecker(q, nil)
	if n := r2.Once(context.Background(), 0); n != 0 || len(done2()) != 0 || q.left() != 1 {
		t.Fatalf("queue down: %d, %v, %d left", n, done2(), q.left())
	}
	r2.Kick()
	r2.Kick() // never waits
}

// Only settings no merge decision reads skip the recheck; the rest, and
// any setting it doesn't know, need it.
func TestChangesDecisions(t *testing.T) {
	t.Parallel()
	for _, s := range []Setting{Merge, RiskyFiles, RiskyFoundOff, Reviewers, AgentDetection, Mode, MaxPerHour, StopAfterBreak, "a_new_setting"} {
		if !ChangesDecisions(s) {
			t.Errorf("%s: no recheck, want one", s)
		}
	}
	for _, s := range []Setting{Label, Agents, AimHours, ClaimMinutes, Instructions, Planner, Improver, Ideas} {
		if ChangesDecisions(s) {
			t.Errorf("%s: a recheck, want none", s)
		}
	}
}

// Once holds every taken recheck's results before it lists any one's
// pull requests, so a slow listing never delays another's holds.
func TestRecheckerHoldsFirst(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	q := &fakeRechecks{now: start, rows: []Recheck{
		{Kind: Repo, Key: "gh:1", Name: "acme/app", Version: 3, Queued: start},
		{Kind: Repo, Key: "gh:2", Name: "acme/web", Version: 3, Queued: start},
	}}
	var mu sync.Mutex
	var calls []string
	note := func(what string) func(context.Context, []string) error {
		return func(_ context.Context, repos []string) error {
			mu.Lock()
			defer mu.Unlock()
			calls = append(calls, what+" "+repos[0])
			return nil
		}
	}
	r := &Rechecker{
		Queue:   func() RecheckQueue { return q },
		Scope:   func(_ context.Context, rc Recheck) ([]string, error) { return []string{rc.Name}, nil },
		Hold:    note("hold"),
		Requeue: note("requeue"),
	}
	if n := r.Once(context.Background(), 0); n != 2 || q.left() != 0 {
		t.Fatalf("%d done, %d left", n, q.left())
	}
	want := []string{"hold acme/app", "hold acme/web", "requeue acme/app", "requeue acme/web"}
	if !slices.Equal(calls, want) {
		t.Fatalf("calls %v, want %v", calls, want)
	}
}

// Under Run, a listing that hangs (a gone repository's retries, an
// outage) doesn't delay a later change's holds, and its lease is renewed
// meanwhile so no other copy takes it over.
func TestRecheckerRunListingApart(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
		q := &fakeRechecks{now: start, renewed: make(chan []string, 16), rows: []Recheck{
			{Kind: Repo, Key: "gh:1", Name: "acme/stuck", Version: 3, Queued: start.Add(-time.Hour)},
		}}
		held := make(chan string, 4)
		listing := make(chan struct{})
		release := make(chan struct{})
		r := &Rechecker{
			Queue: func() RecheckQueue { return q },
			Scope: func(_ context.Context, rc Recheck) ([]string, error) { return []string{rc.Name}, nil },
			Hold: func(_ context.Context, repos []string) error {
				held <- repos[0]
				return nil
			},
			Requeue: func(ctx context.Context, repos []string) error {
				if repos[0] == "acme/stuck" {
					close(listing)
					select {
					case <-release:
					case <-ctx.Done():
					}
				}
				return nil
			},
			RenewEvery: time.Millisecond,
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go r.Run(ctx)
		wait := func(what string, ch <-chan struct{}) {
			t.Helper()
			select {
			case <-ch:
			case <-time.After(30 * time.Second): // only so a broken build doesn't hang
				t.Fatalf("never %s", what)
			}
		}
		waitHeld := func(want string) {
			t.Helper()
			select {
			case got := <-held:
				if got != want {
					t.Fatalf("held %s, want %s", got, want)
				}
			case <-time.After(30 * time.Second):
				t.Fatalf("%s never held", want)
			}
		}
		waitHeld("acme/stuck")
		wait("listed acme/stuck", listing)
		// A later change, while that listing hangs.
		q.add(Recheck{Kind: Repo, Key: "gh:2", Name: "acme/app", Version: 4, Queued: start})
		r.Kick()
		waitHeld("acme/app")
		// The hanging one's lease is renewed.
		for renewedStuck := false; !renewedStuck; {
			select {
			case keys := <-q.renewed:
				renewedStuck = slices.Contains(keys, "gh:1")
			case <-time.After(30 * time.Second):
				t.Fatal("the lease of the recheck being listed was never renewed")
			}
		}
		close(release)
		for q.left() != 0 {
			select {
			case <-time.After(10 * time.Millisecond):
			case <-ctx.Done():
			}
		}
	})
}

// The rechecks' reads of the git host are named and run at Background
// priority, so Report shows them and they pause when the budget is low
// (#3502).
func TestRecheckerCallsAreBackground(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	q := &fakeRechecks{now: start, rows: []Recheck{{Kind: Repo, Key: "gh:1", Name: "acme/app", Version: 1, Queued: start}}}
	type seen struct {
		caller string
		pri    integration.Priority
	}
	got := make(chan seen, 8)
	note := func(ctx context.Context) {
		got <- seen{integration.CallerOf(ctx), integration.PriorityOf(ctx)}
	}
	r := &Rechecker{
		Queue:   func() RecheckQueue { return q },
		Scope:   func(ctx context.Context, rc Recheck) ([]string, error) { note(ctx); return []string{rc.Name}, nil },
		Hold:    func(ctx context.Context, _ []string) error { note(ctx); return nil },
		Requeue: func(ctx context.Context, _ []string) error { note(ctx); return nil },
	}
	if n := r.Once(context.Background(), 0); n != 1 {
		t.Fatalf("Once did %d rechecks, want 1", n)
	}
	close(got)
	n := 0
	for s := range got {
		n++
		if s.caller != "settings recheck" || s.pri != integration.Background {
			t.Errorf("a recheck call ran as %q at priority %v, want \"settings recheck\" at Background", s.caller, s.pri)
		}
	}
	if n == 0 {
		t.Fatal("no recheck call was seen")
	}
}

func TestRequestsModeRunStartsNothingAndStopsWithItsContext(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	q := &fakeRechecks{now: start.Add(time.Hour), rows: []Recheck{{Kind: Repo, Key: "gh:1", Name: "acme/app", Version: 1, Queued: start}}}
	r, done := rechecker(q, nil)
	r.Requests = true
	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan struct{})
	go func() { r.Run(ctx); close(finished) }()
	r.Kick()
	cancel()
	<-finished
	if len(done()) != 0 || q.left() != 1 {
		t.Fatalf("Run did %v, %d left; in requests mode it must do nothing", done(), q.left())
	}
}

// With a clock that never moves, a recheck is done only when its job runs,
// and a second copy running the job after it finds nothing left.
func TestRecheckJobDoesRechecksOnlyWhenRun(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	q := &fakeRechecks{now: start, rows: []Recheck{{Kind: Repo, Key: "gh:1", Name: "acme/app", Version: 3, Queued: start.Add(-time.Hour)}}}
	a, aDone := rechecker(q, nil)
	b, bDone := rechecker(q, nil)
	a.Requests, b.Requests = true, true
	if len(aDone()) != 0 || q.left() != 1 {
		t.Fatal("a recheck was done before its job ran")
	}
	next, err := a.RunDue(context.Background(), "", start)
	if err != nil || !next.Equal(start.Add(RecheckEvery)) {
		t.Fatalf("next %v, err %v; want +%v", next, err, RecheckEvery)
	}
	if !slices.Equal(aDone(), []string{"acme/app"}) || q.left() != 0 {
		t.Fatalf("done %v, %d left; want acme/app done", aDone(), q.left())
	}
	if _, err := b.RunDue(context.Background(), "", start); err != nil || len(bDone()) != 0 {
		t.Fatalf("second copy did %v (%v); one copy at a time", bDone(), err)
	}
}

// A recheck another copy still holds (its lease not ended) isn't taken.
func TestRecheckJobLeavesWhatAnotherCopyHolds(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	q := &fakeRechecks{now: start, rows: []Recheck{{Kind: Repo, Key: "gh:1", Name: "acme/app", Version: 3, Queued: start.Add(-time.Hour)}}}
	q.TakeRechecks(context.Background(), 0, 10) // another copy took it
	r, done := rechecker(q, nil)
	r.Requests = true
	if _, err := r.RunDue(context.Background(), "", start); err != nil || len(done()) != 0 || q.left() != 1 {
		t.Fatalf("did %v, %d left; want it left to its holder", done(), q.left())
	}
}

// In requests mode the leases aren't renewed while a recheck is done: the
// scheduler's lease covers one copy at a time.
func TestRecheckJobDoesNotRenewLeases(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
		q := &fakeRechecks{now: start, renewed: make(chan []string, 4), rows: []Recheck{{Kind: Repo, Key: "gh:1", Name: "acme/app", Version: 3, Queued: start.Add(-time.Hour)}}}
		r, done := rechecker(q, nil)
		r.Requests = true
		r.RenewEvery = time.Nanosecond
		requeue := r.Requeue
		r.Requeue = func(ctx context.Context, repos []string) error {
			r.renew(ctx) // what a renew tick would do now
			return requeue(ctx, repos)
		}
		r.RunDue(context.Background(), "", start)
		if len(done()) != 1 {
			t.Fatalf("done %v", done())
		}
		// renew() on its own still works (always mode); RunDue must not start
		// the renewing loop, so only the explicit call above may show up.
		if n := len(q.renewed); n > 1 {
			t.Fatalf("%d renewals, want at most the one explicit call", n)
		}
	})
}

// #5126: in requests mode a save's kick wakes the recheck job, and the
// job's next run on this copy takes the recheck queued just now: no tick
// and no wait for RecheckGrace (the clock never moves). A run with no kick
// still leaves a fresh recheck for its saving copy, and a later kick-less
// run waits for RecheckGrace again.
func TestRecheckJobKickedTakesTheSaveAtOnce(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	q := &fakeRechecks{now: start}
	r, done := rechecker(q, nil)
	r.Requests = true
	woke := 0
	r.Wake = func() { woke++ }

	q.add(Recheck{Kind: Repo, Key: "gh:1", Name: "acme/app", Version: 1, Queued: start})
	if _, err := r.RunDue(context.Background(), "", start); err != nil || len(done()) != 0 {
		t.Fatalf("an unkicked run did %v (%v); a fresh recheck waits RecheckGrace", done(), err)
	}
	r.Kick()
	if woke != 1 {
		t.Fatalf("Kick woke the job %d times, want 1", woke)
	}
	if _, err := r.RunDue(context.Background(), "", start); err != nil || !slices.Equal(done(), []string{"acme/app"}) || q.left() != 0 {
		t.Fatalf("after Kick: done %v, %d left, err %v; want acme/app done at once", done(), q.left(), err)
	}
	q.add(Recheck{Kind: Repo, Key: "gh:2", Name: "acme/other", Version: 1, Queued: start})
	if _, err := r.RunDue(context.Background(), "", start); err != nil || len(done()) != 1 {
		t.Fatalf("a second run without a kick did %v (%v); the kick counts once", done(), err)
	}
}

// #5126: in always mode Kick doesn't call Wake; Run's own kick does it.
func TestKickWakesOnlyInRequestsMode(t *testing.T) {
	t.Parallel()
	r, _ := rechecker(&fakeRechecks{}, nil)
	woke := 0
	r.Wake = func() { woke++ }
	r.Kick()
	if woke != 0 {
		t.Fatalf("always mode woke the job %d times", woke)
	}
}
