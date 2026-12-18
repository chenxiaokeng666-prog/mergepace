package route

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/github"
)

// endRace is memHandoffs where another copy saves a newer hand-off of the
// task between the read and the end (before, once).
type endRace struct {
	*memHandoffs
	before func()
}

func (e *endRace) EndHandoff(ctx context.Context, repo, task string, through time.Time) error {
	if f := e.before; f != nil {
		e.before = nil
		f()
	}
	return e.memHandoffs.EndHandoff(ctx, repo, task, through)
}

// A hand-off ends through its own saved time, not the time of the end: a
// newer one another copy saved for the task after the read is kept
// (#6283).
func TestHandoffEndKeepsNewerSave(t *testing.T) {
	t.Parallel()
	at := now
	h := &memHandoffs{}
	f := handoffFake()
	r := handoffRouter(t, f, h, &at)
	newer := Handoff{Task: "#11", Branch: handoffBranch + "-2", Paths: []string{"web/src/settings/**"}, SavedAt: at.Add(-time.Minute)}
	r.Handoffs = &endRace{memHandoffs: h, before: func() {
		if err := h.SaveHandoff(context.Background(), "acme/app", newer, time.Hour, 10); err != nil {
			t.Error(err)
		}
	}}
	f.open = []github.PullRequest{samePull(21, handoffBranch, "octo")}
	f.files = map[int][]string{21: {"web/src/settings/page.ts"}}
	r.Invalidate("acme/app")
	next(t, r, "octo/b9")
	if h.count() != 1 || h.rows[0].Branch != newer.Branch {
		t.Fatalf("rows after the end: %+v, want the newer hand-off kept", h.rows)
	}
}

// After each decision's read, OnHandoffsWaiting is told the hand-offs
// still waiting and when the repository's last event arrived; nothing
// when none waits (#6283).
func TestOnHandoffsWaiting(t *testing.T) {
	t.Parallel()
	at := now
	h := &memHandoffs{}
	f := handoffFake()
	r := handoffRouter(t, f, h, &at)
	type told struct {
		repo    string
		waiting []Handoff
		event   time.Time
	}
	var mu sync.Mutex
	var got []told
	r.OnHandoffsWaiting(func(repo string, waiting []Handoff, event time.Time) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, told{repo, waiting, event})
	})
	last := func() (told, int) {
		mu.Lock()
		defer mu.Unlock()
		if len(got) == 0 {
			return told{}, 0
		}
		return got[len(got)-1], len(got)
	}
	next(t, r, "octo/b9")
	w, n := last()
	if n == 0 || w.repo != "acme/app" || len(w.waiting) != 1 || w.waiting[0].Branch != handoffBranch || !w.event.IsZero() {
		t.Fatalf("told %+v (%d times), want #11's branch and no event", w, n)
	}
	// An event: its time is told.
	r.Changed("acme/app", Change{Tasks: true})
	next(t, r, "octo/b10")
	if w, _ := last(); !w.event.Equal(at) {
		t.Fatalf("told event %v, want %v", w.event, at)
	}
	// The pull request opened: the hand-off ended, nothing more is told.
	f.open = []github.PullRequest{samePull(21, handoffBranch, "octo")}
	f.files = map[int][]string{21: {"web/src/settings/page.ts"}}
	r.Invalidate("acme/app")
	_, before := last()
	next(t, r, "octo/b11")
	if _, after := last(); after != before {
		t.Fatalf("told %d more times with nothing waiting", after-before)
	}
}
