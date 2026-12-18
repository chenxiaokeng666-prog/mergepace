package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/settings"
)

// countReads counts the calls app makes to the code host.
type countReads struct {
	next http.RoundTripper
	n    *atomic.Int64
}

func (c countReads) RoundTrip(r *http.Request) (*http.Response, error) {
	c.n.Add(1)
	return c.next.RoundTrip(r)
}

func countHostReads(app *Server) *atomic.Int64 {
	n := &atomic.Int64{}
	hc := *app.GitHub.HTTP
	next := hc.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	hc.Transport = countReads{next: next, n: n}
	app.GitHub.HTTP = &hc
	return n
}

// savedHold is a MergeHoldStore with one saved hold after a dropped
// delivery, made at at, or err when it can't be read.
type savedHold struct {
	at  time.Time
	err error
}

func (h savedHold) NoteMergeHold(context.Context, string, time.Time, time.Time) error { return nil }

func (h savedHold) MergeHold(_ context.Context, _ string, since time.Time) (time.Time, error) {
	if h.err != nil || h.at.Before(since) {
		return time.Time{}, h.err
	}
	return h.at, nil
}

func heldNow(app *Server, repo string) []int {
	q := app.queue()
	q.mu.Lock()
	defer q.mu.Unlock()
	var out []int
	for pr := range q.brakeLocked().heldPRs(repo) {
		out = append(out, pr)
	}
	slices.Sort(out)
	return out
}

// A restart mid-burst (#3951): three open pull requests were checked on
// their heads by the copy that stopped, the brake held them, and #3 got a
// new head while no copy ran. The new copy checks #3 at start, keeps the
// saved checks of #1 and #2 (no read: #3697) and, while the saved brake
// holds, notes them held again, so they are checked as soon as the brake
// lifts by itself, as the copy that held them would have done, with no read
// of its own. With nothing holding, or the brake unreadable, nothing is
// noted and nothing more is checked.
func TestReconcilerRebuildsBrakeHoldsAfterRestart(t *testing.T) {
	t.Parallel()

	t0 := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	stopSince := t0.Add(-time.Hour)
	for _, c := range []struct {
		name  string
		setup func(app *Server, restart time.Time)
		lifts time.Duration // after the restart; 0: nothing to lift
		held  bool
	}{
		{"stop until main is green", func(app *Server, restart time.Time) {
			q := app.queue()
			q.mu.Lock()
			q.brakeLocked().stops.Put("acme/a", &settings.MergeStop{PR: 41, Commit: "bad0bad0bad0", Since: stopSince})
			q.mu.Unlock()
			app.Events.Add(events.Event{At: stopSince, Repo: "acme/a", Kind: events.MainRed, PR: 41, Detail: "bad0bad0bad0"})
			app.Events.Add(events.Event{At: restart.Add(-time.Minute), Repo: "acme/a", Kind: events.MainGreen})
		}, 30 * time.Minute, true},
		{"a dropped delivery's hour", func(app *Server, restart time.Time) {
			app.MergeHolds = savedHold{at: restart.Add(-50 * time.Minute)}
		}, 10 * time.Minute, true},
		{"nothing holds", func(*Server, time.Time) {}, 0, false},
		{"the saved hold can't be read", func(app *Server, _ time.Time) {
			app.MergeHolds = savedHold{err: errors.New("database down")}
		}, 0, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			db := newFakeSweepFacts()
			open := map[string]int{"acme/a": 3}
			now := t0
			clock := func() time.Time { return now }

			first, taken, _ := sweepFixture(t, open)
			first.Now = clock
			first.KeepSweepFacts(db)
			q := first.queue()
			q.mu.Lock()
			q.facts.start = func(time.Duration) time.Duration { return 0 }
			q.mu.Unlock()
			first.sweepOpenPulls(context.Background(), []string{"acme/a"}, 0, 0)
			if got := taken(); !slices.Equal(got, []int{1, 2, 3}) {
				t.Fatalf("first copy queued %v, want [1 2 3]", got)
			}
			for pr := 1; pr <= 3; pr++ {
				decidedHere(first, "acme/a", pr, fmt.Sprintf("s%d", pr), "success", now)
			}
			if err := first.SaveSweepFacts(context.Background()); err != nil {
				t.Fatal(err)
			}

			// The restart, minutes later.
			now = now.Add(5 * time.Minute)
			second, taken2, setHead := sweepFixture(t, open)
			second.Now = clock
			second.KeepSweepFacts(db)
			setHead("acme/a#3", "s3-new")
			c.setup(second, now)
			reads := countHostReads(second)
			if got := startupQueued(t, second, taken2, "acme/a"); !slices.Equal(got, []int{3}) {
				t.Fatalf("start queued %v, want [3]: only the new head", got)
			}
			if n := reads.Load(); n != 1 {
				t.Fatalf("%d reads at the code host at start, want 1 (the open pull requests)", n)
			}
			want := []int(nil)
			if c.held {
				want = []int{1, 2}
			}
			if got := heldNow(second, "acme/a"); !slices.Equal(got, want) {
				t.Fatalf("held after the restart: %v, want %v", got, want)
			}

			// Still held: looked at, nothing checked.
			second.brakeRecheck(context.Background(), "")
			if got := taken2(); len(got) != 0 {
				t.Fatalf("checked %v while the brake holds", got)
			}
			if c.lifts == 0 {
				return
			}
			now = now.Add(c.lifts + time.Minute)
			second.brakeRecheck(context.Background(), "")
			// A stop that ends also queues every open pull request in the
			// background (afterBrake), so wait for that listing to end: the
			// held ones are always checked, and #3 may be queued with them.
			q = second.queue()
			waitUntil(t, "the open pull requests to be listed", func() bool {
				q.mu.Lock()
				defer q.mu.Unlock()
				return !q.listing["acme/a"]
			})
			got := taken2()
			if !slices.Contains(got, 1) || !slices.Contains(got, 2) || len(got) > 3 {
				t.Fatalf("once the brake lifted, checked %v, want [1 2] (and maybe 3)", got)
			}
		})
	}
}
