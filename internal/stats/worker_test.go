package stats

import (
	"context"
	"slices"
	"sync"
	"time"
)

// fakeStore keeps events per repository and records what the worker does.
type fakeStore struct {
	mu      sync.Mutex
	active  []string // EventRepos(since ≤ 24 hours)
	known   []string // EventRepos(longer)
	evs     map[string][]Event
	saved   []Rows
	locked  map[string]bool // repositories another copy refreshes
	deletes int
	reads   int // EventRepos calls
	clock   *time.Time

	// gate, when set, makes every Events call wait for it, and cur/most
	// track how many ran at once.
	gate      chan struct{}
	cur, most int
	failSave  error
	failList  error       // EventRepos fails with it
	tries     []time.Time // when each Save was called (on the fake clock)

	// marks and noticed behave like the saved rows: each save overwrites
	// the days and pull requests it holds.
	marks   map[time.Time]bool
	noticed map[int]time.Time
}

func (f *fakeStore) Marks(_ context.Context, _ string, _ time.Time) ([]time.Time, map[int]time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var days []time.Time
	for d, m := range f.marks {
		if m {
			days = append(days, d)
		}
	}
	n := map[int]time.Time{}
	for pr, t := range f.noticed {
		n[pr] = t
	}
	return days, n, nil
}

func (f *fakeStore) EventRepos(_ context.Context, since time.Time) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	if f.failList != nil {
		return nil, f.failList
	}
	if f.clock.Sub(since) < 48*time.Hour { // the 24-hour window asks for the active ones
		return f.active, nil
	}
	return f.known, nil
}

func (f *fakeStore) Events(_ context.Context, repo string, since time.Time, prs []int, tasks []string) ([]Event, error) {
	f.mu.Lock()
	f.cur++
	f.most = max(f.most, f.cur)
	gate := f.gate
	f.mu.Unlock()
	if gate != nil {
		<-gate
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cur--
	var out []Event
	for _, e := range f.evs[repo] {
		if !e.At.Before(since) || slicesHas(prs, e.PR) || e.Task != "" && slicesHasS(tasks, e.Task) {
			out = append(out, e)
		}
	}
	return out, nil
}

func slicesHas(l []int, n int) bool {
	for _, x := range l {
		if x == n && n != 0 {
			return true
		}
	}
	return false
}

func slicesHasS(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func (f *fakeStore) Save(_ context.Context, rows Rows) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tries = append(f.tries, *f.clock)
	if f.failSave != nil {
		return f.failSave
	}
	f.saved = append(f.saved, rows)
	if f.marks == nil {
		f.marks, f.noticed = map[time.Time]bool{}, map[int]time.Time{}
	}
	for _, d := range rows.Days {
		f.marks[d.Date] = slices.ContainsFunc(rows.Incomplete, d.Date.Equal)
	}
	for _, p := range rows.Pulls {
		if p.Outcome == OutcomeUnknownEnd {
			f.noticed[p.PR] = p.Ended
		} else {
			delete(f.noticed, p.PR)
		}
	}
	return nil
}

func (f *fakeStore) TryLock(_ context.Context, repo string) (func(), bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.locked[repo] {
		return nil, false
	}
	return func() {}, true
}

func (f *fakeStore) DeleteOld(context.Context, time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletes++
	return nil
}

func (f *fakeStore) savedRepos() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, r := range f.saved {
		out = append(out, r.Repo)
	}
	return out
}

func (f *fakeStore) reset() {
	f.mu.Lock()
	f.saved = nil
	f.mu.Unlock()
}

var wnow = time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)

func newWorker(f *fakeStore) (*Worker, *time.Time) {
	clock := wnow
	f.clock = &clock
	return &Worker{Store: f, Now: func() time.Time { return clock }, Tick: time.Minute}, &clock
}

// step runs one look for work and waits for the refreshes it started.
func step(w *Worker) {
	w.Step(context.Background())
	w.Wait()
}
