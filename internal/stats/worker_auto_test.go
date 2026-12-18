package stats

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"sync"
	"testing"
	"time"
)

// fakeAuto is an AutoStore and an Applier in memory: the saved ticks and
// changes outlive a Worker (a restart, or a second server copy).
type fakeAuto struct {
	mu      sync.Mutex
	since   map[AutoKey]time.Time // held since, per held suggestion
	applied map[AutoKey]int       // changes made
	list    []Suggestion          // Suggestions' answer
	listErr error
	facts   ApplyFacts
	failErr error // Apply fails with it
	applies int   // Apply calls
	reads   int   // Facts calls
}

func newFakeAuto(list ...Suggestion) *fakeAuto {
	return &fakeAuto{since: map[AutoKey]time.Time{}, applied: map[AutoKey]int{}, list: list,
		facts: ApplyFacts{Read: true, Apply: "auto"}}
}

func (f *fakeAuto) HeldOn(_ context.Context, _ string, held []AutoKey, now time.Time) (map[AutoKey]AutoSeen, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	keep := map[AutoKey]time.Time{}
	out := map[AutoKey]AutoSeen{}
	for _, k := range held {
		since, ok := f.since[k]
		if !ok || now.Before(since) {
			since = now
		}
		keep[k] = since
		seen := []time.Time{now}
		if since.Before(now) {
			seen = []time.Time{since, now}
		}
		out[k] = AutoSeen{Seen: seen, Applied: f.applied[k] > 0}
	}
	f.since = keep
	return out, nil
}

func (f *fakeAuto) Suggestions(context.Context, string, time.Time) ([]Suggestion, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.list, f.listErr
}

func (f *fakeAuto) Facts(context.Context, string, Suggestion, AutoTarget, time.Time) ApplyFacts {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	return f.facts
}

func (f *fakeAuto) Apply(_ context.Context, _ string, s Suggestion, t AutoTarget, _ time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.applies++
	if f.failErr != nil {
		return false, f.failErr
	}
	k := autoKey(s, t)
	if f.applied[k] > 0 {
		return false, nil // the saved row is unique per repository, rule and target
	}
	f.applied[k]++
	return true, nil
}

func (f *fakeAuto) made() map[AutoKey]int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return maps.Clone(f.applied)
}

var (
	clashSuggestion = Suggestion{ID: SuggestFileClash, Kind: KindAuto, Numbers: []Number{{"File", "internal/web/server.go"}}}
	waitSuggestion  = Suggestion{ID: SuggestWaitsOnTask, Kind: KindAuto, HostLink: HostTask, HostRef: "#44"}
	clashKey        = AutoKey{Rule: SuggestFileClash, Target: "internal/web/server.go"}
	waitKey         = AutoKey{Rule: SuggestWaitsOnTask, Target: "#44"}
)

// autoWorker is a worker with AutoApply on, applying through a.
func autoWorker(a *fakeAuto) (*Worker, *time.Time) {
	w, clock := newWorker(&fakeStore{evs: map[string][]Event{}})
	w.AutoApply, w.Auto, w.Applier = true, a, a
	return w, clock
}

// With AutoApply on, an auto suggestion seen on two ticks 15 minutes apart
// is applied once (rule 9 and rule 10 each), never on its first tick, and
// not again on later ticks. With it off nothing is read or applied (#4933).
func TestRefreshAppliesAutoSuggestions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := newFakeAuto(clashSuggestion, waitSuggestion, Suggestion{ID: SuggestTestsFail, Kind: KindAsk})
	w, _ := autoWorker(a)
	if err := w.Refresh(ctx, "acme/app", wnow); err != nil {
		t.Fatal(err)
	}
	if got := a.made(); len(got) != 0 || a.reads != 0 {
		t.Fatalf("first tick: made %v, %d settings reads; want none", got, a.reads)
	}
	if err := w.Refresh(ctx, "acme/app", wnow.Add(ApplyHeldFor-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := a.made(); len(got) != 0 {
		t.Fatalf("14 minutes on: made %v", got)
	}
	for _, m := range []time.Duration{ApplyHeldFor, 2 * ApplyHeldFor, 3 * ApplyHeldFor} {
		if err := w.Refresh(ctx, "acme/app", wnow.Add(m)); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := a.made(), map[AutoKey]int{clashKey: 1, waitKey: 1}; !reflect.DeepEqual(got, want) {
		t.Fatalf("made %v, want %v", got, want)
	}
	if a.applies != 2 {
		t.Fatalf("Apply called %d times, want 2: a made change isn't tried again", a.applies)
	}

	off := newFakeAuto(clashSuggestion)
	w, _ = autoWorker(off)
	w.AutoApply = false
	for _, m := range []time.Duration{0, ApplyHeldFor} {
		if err := w.Refresh(ctx, "acme/app", wnow.Add(m)); err != nil {
			t.Fatal(err)
		}
	}
	if len(off.since) != 0 || off.reads != 0 || off.applies != 0 {
		t.Fatalf("AutoApply off: %v saved, %d reads, %d applies", off.since, off.reads, off.applies)
	}
}

// A lock above, a change by hand, suggestions.apply ask or settings that
// can't be read apply nothing; a tick on which the suggestion doesn't hold
// starts the two ticks again; a failed read or save applies nothing and the
// next tick tries again (#4933).
func TestRefreshAutoSuggestionsHeldBack(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for name, facts := range map[string]ApplyFacts{
		"locked":      {Read: true, Apply: "auto", LockedAbove: true},
		"by hand":     {Read: true, Apply: "auto", SetByHand: wnow.Add(-24 * time.Hour)},
		"ask":         {Read: true, Apply: "ask"},
		"unreadable":  {},
		"apply blank": {Read: true},
	} {
		a := newFakeAuto(clashSuggestion)
		a.facts = facts
		w, _ := autoWorker(a)
		for _, m := range []time.Duration{0, ApplyHeldFor, 2 * ApplyHeldFor} {
			if err := w.Refresh(ctx, "acme/app", wnow.Add(m)); err != nil {
				t.Fatal(err)
			}
		}
		if a.applies != 0 || a.reads != 2 {
			t.Errorf("%s: %d applies, %d reads; want none, 2", name, a.applies, a.reads)
		}
	}

	// Not held on one tick: it starts again.
	a := newFakeAuto(clashSuggestion)
	w, _ := autoWorker(a)
	tick := func(m time.Duration, list ...Suggestion) {
		t.Helper()
		a.mu.Lock()
		a.list = list
		a.mu.Unlock()
		if err := w.Refresh(ctx, "acme/app", wnow.Add(m)); err != nil {
			t.Fatal(err)
		}
	}
	tick(0, clashSuggestion)
	tick(ApplyHeldFor)
	tick(2*ApplyHeldFor, clashSuggestion)
	if a.applies != 0 {
		t.Fatalf("held, not held, held: %d applies, want 0", a.applies)
	}
	// A read that fails says nothing about the tick: the run goes on.
	a.listErr = errors.New("database down")
	tick(3*ApplyHeldFor, clashSuggestion)
	a.listErr = nil
	a.failErr = errors.New("save failed")
	tick(4*ApplyHeldFor, clashSuggestion)
	if got := a.made(); len(got) != 0 || a.applies != 1 {
		t.Fatalf("failed save: made %v after %d tries", got, a.applies)
	}
	a.failErr = nil
	tick(5*ApplyHeldFor, clashSuggestion)
	if got := a.made(); got[clashKey] != 1 {
		t.Fatalf("retried on the next tick: made %v", got)
	}
}

// The saved ticks count after a restart, and two workers on one database
// make a change once (#4933).
func TestRefreshAutoSuggestionsRestartAndCopies(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := newFakeAuto(clashSuggestion)
	before, _ := autoWorker(a)
	if err := before.Refresh(ctx, "acme/app", wnow); err != nil {
		t.Fatal(err)
	}
	// Restarted: a new worker, the same saved ticks.
	after, _ := autoWorker(a)
	if err := after.Refresh(ctx, "acme/app", wnow.Add(ApplyHeldFor)); err != nil {
		t.Fatal(err)
	}
	if got := a.made(); got[clashKey] != 1 {
		t.Fatalf("after a restart: made %v", got)
	}

	b := newFakeAuto(clashSuggestion)
	one, _ := autoWorker(b)
	two, _ := autoWorker(b)
	for _, m := range []time.Duration{0, ApplyHeldFor} {
		var wg sync.WaitGroup
		for _, w := range []*Worker{one, two} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := w.Refresh(ctx, "acme/app", wnow.Add(m)); err != nil {
					t.Error(err)
				}
			}()
		}
		wg.Wait()
	}
	if got := b.made(); got[clashKey] != 1 {
		t.Fatalf("two workers: made %v, want once", got)
	}
}
