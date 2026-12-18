package stats

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"
)

// A refresh that doesn't save (the save fails, or another copy holds the
// lock) is tried again once KickGap has passed, not at the repository's
// next slot (a day for a quiet one), and only once it saved does it wait
// for its slot again (#827, item 1).
func TestFailedRefreshIsRetriedAfterKickGap(t *testing.T) {
	for name, fail := range map[string]func(f *fakeStore, on bool){
		"save fails": func(f *fakeStore, on bool) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.failSave = nil
			if on {
				f.failSave = errors.New("down")
			}
		},
		"lock held": func(f *fakeStore, on bool) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.locked = map[string]bool{"acme/quiet": on}
		},
	} {
		f := &fakeStore{known: []string{"acme/quiet"}}
		w, clock := newWorker(f)
		fail(f, true)
		step(w) // first seen: refreshed, and it doesn't save
		fail(f, false)
		*clock = wnow.Add(time.Minute)
		step(w)
		if got := f.savedRepos(); len(got) != 0 {
			t.Fatalf("%s: retried within the gap: %v", name, got)
		}
		*clock = wnow.Add(KickGap)
		step(w)
		if got := f.savedRepos(); len(got) != 1 {
			t.Fatalf("%s: not retried once the gap was over: %v", name, got)
		}
		for m := 1; m <= 30; m++ {
			*clock = wnow.Add(KickGap + time.Duration(m)*time.Minute)
			step(w)
		}
		if got := f.savedRepos(); len(got) != 1 {
			t.Fatalf("%s: refreshed again after it saved: %v", name, got)
		}
	}
}

// The list of active repositories is read every few minutes, not on every
// tick (#827, item 2); the known list stays hourly.
func TestActiveListIsReadEveryFiveMinutes(t *testing.T) {
	f := &fakeStore{active: []string{"acme/a"}, known: []string{"acme/a"}}
	w, clock := newWorker(f)
	for m := 0; m < 10; m++ {
		*clock = wnow.Add(time.Duration(m) * time.Minute)
		step(w)
	}
	f.mu.Lock()
	reads := f.reads
	f.mu.Unlock()
	if reads != 3 { // active at 0 and 5 minutes, known at 0
		t.Fatalf("%d list reads in 10 ticks, want 3", reads)
	}
}

// gaps runs w every minute from start for minutes, and returns the
// minutes between the saves it tried (#835).
func gaps(w *Worker, f *fakeStore, clock *time.Time, start time.Time, minutes int) []int {
	f.mu.Lock()
	f.tries = nil
	f.mu.Unlock()
	for m := 0; m <= minutes; m++ {
		*clock = start.Add(time.Duration(m) * time.Minute)
		step(w)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []int
	for i := 1; i < len(f.tries); i++ {
		out = append(out, int(f.tries[i].Sub(f.tries[i-1])/time.Minute))
	}
	return out
}

// A repository whose refresh fails again and again is tried less often
// each time: 5 minutes, then double, up to its slot length (a day for a
// quiet one). A saved refresh starts the count again (#835, item 1).
func TestFailingRefreshBacksOff(t *testing.T) {
	f := &fakeStore{known: []string{"acme/quiet"}, failSave: errors.New("bad row")}
	w, clock := newWorker(f)
	if got, want := gaps(w, f, clock, wnow, 160), []int{5, 10, 20, 40, 80}; !reflect.DeepEqual(got, want) {
		t.Fatalf("minutes between tries %v, want %v", got, want)
	}
	if got := gapOf(w, "acme/quiet", QuietEvery); got != 160*time.Minute {
		t.Fatalf("next wait %v, want 160m", got)
	}

	// The next try saves: the count starts again.
	f.mu.Lock()
	f.failSave = nil
	f.mu.Unlock()
	*clock = wnow.Add(155 * time.Minute).Add(160 * time.Minute)
	step(w)
	if got := f.savedRepos(); len(got) != 1 {
		t.Fatalf("not retried once the wait was over: %v", got)
	}
	if got := gapOf(w, "acme/quiet", QuietEvery); got != KickGap {
		t.Fatalf("wait after a save %v, want %v", got, KickGap)
	}

	// It fails again later (a merge asks): retried after 5 minutes, not
	// after the long wait it had reached.
	f.mu.Lock()
	f.failSave = errors.New("bad row")
	f.mu.Unlock()
	w.Kick("acme/quiet")
	later := clock.Add(KickGap)
	if got, want := gaps(w, f, clock, later, 16), []int{5, 10}; !reflect.DeepEqual(got, want) {
		t.Fatalf("after a save, minutes between tries %v, want %v", got, want)
	}
}

// An active repository's wait stops growing at its slot length.
func TestFailingActiveRefreshWaitsAtMostItsSlot(t *testing.T) {
	f := &fakeStore{active: []string{"acme/a"}, known: []string{"acme/a"}, failSave: errors.New("bad row")}
	w, clock := newWorker(f)
	w.Kick("acme/a")
	if got, want := gaps(w, f, clock, wnow, 61), []int{5, 10, 15, 15, 15}; !reflect.DeepEqual(got, want) {
		t.Fatalf("minutes between tries %v, want %v", got, want)
	}
}

// A held lock isn't a failure: it is retried after KickGap every time.
func TestHeldLockDoesNotBackOff(t *testing.T) {
	f := &fakeStore{known: []string{"acme/a"}, locked: map[string]bool{"acme/a": true}}
	w, clock := newWorker(f)
	for m := 0; m <= 30; m++ {
		*clock = wnow.Add(time.Duration(m) * time.Minute)
		step(w)
	}
	if got := gapOf(w, "acme/a", QuietEvery); got != KickGap {
		t.Fatalf("wait with the lock held %v, want %v", got, KickGap)
	}
}

// The failure counts are bounded like the kicked set.
func TestFailureCountsAreBounded(t *testing.T) {
	w := &Worker{fails: map[string]int{}}
	for i := 0; i < keepRepos; i++ {
		w.fails[fmt.Sprintf("acme/r%d", i)] = 1
	}
	f := &fakeStore{known: []string{"acme/new"}, failSave: errors.New("bad row")}
	w.Store, w.Now = f, func() time.Time { return wnow }
	f.clock = &wnow
	step(w)
	if len(w.fails) != keepRepos {
		t.Fatalf("%d failure counts, want at most %d", len(w.fails), keepRepos)
	}
}

func gapOf(w *Worker, repo string, period time.Duration) time.Duration {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.gapLocked(repo, period)
}

// When the first read of the active list fails, there is no list to fall
// back on: none is used, and every tick reads again until one works
// (#835, item 2).
func TestActiveListFailedFirstReadIsReadAgain(t *testing.T) {
	f := &fakeStore{active: []string{"acme/a"}, known: []string{"acme/a"}, failList: errors.New("down")}
	w, clock := newWorker(f)
	var logged int
	w.Log = func(string, ...any) { logged++ }
	for m := 0; m < 3; m++ {
		*clock = wnow.Add(time.Duration(m) * time.Minute)
		if got := w.activeRepos(context.Background(), *clock); got != nil {
			t.Fatalf("tick %d: %v, want no list", m, got)
		}
	}
	f.mu.Lock()
	reads := f.reads
	f.failList = nil
	f.mu.Unlock()
	if reads != 3 || logged != 3 {
		t.Fatalf("%d reads and %d warnings in 3 failing ticks, want 3 each", reads, logged)
	}
	*clock = wnow.Add(3 * time.Minute)
	if got := w.activeRepos(context.Background(), *clock); !reflect.DeepEqual(got, []string{"acme/a"}) {
		t.Fatalf("after the read works: %v", got)
	}
}
