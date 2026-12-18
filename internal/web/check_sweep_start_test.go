package web

import (
	"context"
	"testing"
	"time"
)

// spreadFixture is a new server copy (no paces) whose sweep picks the first
// listing of the repositories, in the order it meets them, from offsets.
func spreadFixture(t *testing.T, repos []string, offsets []time.Duration) (app *Server, now *time.Time, round func()) {
	t.Helper()
	open := map[string]int{}
	for _, r := range repos {
		open[r] = 1
	}
	app, _, _ = sweepFixture(t, open)
	clock := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { return clock }
	n := 0
	q := app.queue()
	q.mu.Lock()
	q.sweepSpread = func(max time.Duration) time.Duration {
		d := offsets[n]
		n++
		if d >= max {
			t.Errorf("spread asked %v for a first listing, want it below one round (%v)", d, max)
		}
		return d
	}
	q.mu.Unlock()
	return app, &clock, func() { app.sweepOpenPulls(context.Background(), repos, 0, 0) }
}

func listedAt(app *Server, repo string) time.Time {
	q := app.queue()
	q.mu.Lock()
	defer q.mu.Unlock()
	if p := q.paces[repo]; p != nil {
		return p.listed
	}
	return time.Time{}
}

// A new server copy has no paces: the sweep lists each repository at its own
// point of the first round, not all at once; each is listed within a round.
func TestSweepFirstListingsAreSpreadOverARound(t *testing.T) {
	t.Parallel()

	repos := []string{"acme/a", "acme/b", "acme/c"}
	offsets := []time.Duration{2 * time.Minute, 7 * time.Minute, 12 * time.Minute}
	app, now, round := spreadFixture(t, repos, offsets)
	t0 := *now
	got := map[string]time.Time{}
	for ; now.Sub(t0) <= app.checkRound(); *now = now.Add(time.Minute) {
		round()
		for _, r := range repos {
			if at := listedAt(app, r); !at.IsZero() && got[r].IsZero() {
				got[r] = at
			}
		}
	}
	for i, r := range repos {
		if want := t0.Add(offsets[i]); !got[r].Equal(want) {
			t.Errorf("%s first listed at %v, want %v", r, got[r], want)
		}
	}
}

// An event, an agent call or a page visit makes a repository due at once,
// whatever its start; so does nothing else.
func TestSweepFirstListingStartsAtOnceOnActivity(t *testing.T) {
	t.Parallel()

	repos := []string{"acme/a", "acme/b", "acme/c"}
	far := 14 * time.Minute
	app, now, round := spreadFixture(t, repos, []time.Duration{far, far, far})
	t0 := *now
	round() // makes the paces; none is listed yet
	for _, r := range repos {
		if !listedAt(app, r).IsZero() {
			t.Fatalf("%s listed at the start, want it later in the round", r)
		}
	}
	app.noteRepoActive("acme/a") // an agent call or a visit
	app.queueCheck("acme/b", 1)  // an event
	*now = now.Add(time.Second)
	round()
	for _, r := range []string{"acme/a", "acme/b"} {
		if !listedAt(app, r).Equal(t0.Add(time.Second)) {
			t.Errorf("%s listed at %v, want at once after its activity", r, listedAt(app, r))
		}
	}
	if !listedAt(app, "acme/c").IsZero() {
		t.Errorf("acme/c (no activity) listed at %v, want not before its start", listedAt(app, "acme/c"))
	}
}
