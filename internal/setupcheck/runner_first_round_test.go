package setupcheck

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

// A copy that starts with fresh saved checks makes no reads for them until
// each is a round old, and then reads each once: in the second round, not
// again right after; a repository with no saved check, or one that can't be
// read, is checked in the first round.
func TestFirstRoundSkipsFreshSavedChecks(t *testing.T) {
	t.Parallel()
	db := &fakeSaved{m: map[string]Result{
		"acme/a": {Repo: "acme/a", Rows: []Row{{Key: "x"}}, Checked: runAt.Add(-5 * time.Minute)},
		"acme/b": {Repo: "acme/b", Rows: []Row{{Key: "x"}}, Checked: runAt.Add(-time.Hour)}, // old
		// acme/c: none saved
		"acme/d": {Repo: "acme/d", Checked: runAt.Add(-time.Minute)},                               // no rows: unreadable
		"acme/e": {Repo: "acme/e", Rows: []Row{{Key: "x"}}, Checked: runAt.Add(-10 * time.Minute)}, // fresh at the start (+3m), due at +5m
	}}
	dueAt := map[string]time.Time{}
	for repo, res := range db.m {
		if len(res.Rows) > 0 {
			dueAt[repo] = res.Checked.Add(DefaultEvery)
		}
	}
	c := &fakeClock{now: runAt}
	type read struct {
		repo  string
		at    time.Time
		round int // from 1
	}
	var reads []read
	h := &fakeHost{repos: []string{"acme/a", "acme/b", "acme/c", "acme/d", "acme/e"}}
	h.onRead = func(repo string) {
		c.mu.Lock()
		round := len(c.marks)
		c.mu.Unlock()
		reads = append(reads, read{repo, c.Now(), round})
	}
	var started []time.Duration
	r := &Runner{Host: h, Settings: fakeSettings{}, Saved: db, Parallel: 1,
		Start: func(round time.Duration) time.Duration { started = append(started, round); return 3 * time.Minute }}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c.stopAfter, c.cancel = 2, cancel
	h.onRepos = c.listed
	r.Now = c.Now
	r.After = func(d time.Duration) <-chan time.Time { // time passes as Run waits
		c.Advance(d)
		return c.After(d)
	}
	done := make(chan struct{})
	go func() { r.Run(ctx); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run didn't stop")
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	var first []string
	count := map[string]int{}
	for _, rd := range reads {
		if rd.round > 2 {
			continue // the third round may start a check before Run sees the end
		}
		count[rd.repo]++
		if count[rd.repo] == 1 && len(first) < 3 {
			first = append(first, rd.repo)
		}
		if due, ok := dueAt[rd.repo]; ok && rd.at.Before(due) {
			t.Errorf("%s read at %s, before its saved check was a round old", rd.repo, rd.at.Format(time.TimeOnly))
		}
	}
	slices.Sort(first)
	if strings.Join(first, ",") != "acme/b,acme/c,acme/d" {
		t.Fatalf("first round read %v: want only the repositories without a fresh saved check", first)
	}
	want := map[string]int{"acme/a": 1, "acme/b": 2, "acme/c": 2, "acme/d": 2, "acme/e": 1}
	if !maps.Equal(count, want) {
		t.Fatalf("reads over two rounds %v, want %v: a fresh repository is read once", count, want)
	}
	if len(started) != 1 || started[0] != DefaultEvery {
		t.Fatalf("Start asked %v, want once for a round of %s", started, DefaultEvery)
	}
	if w := c.round(0); len(w) == 0 || w[0] != 3*time.Minute {
		t.Fatalf("first round's waits %v: want it to start after Start's 3m", w)
	}
}

// When Saved can't be read, every repository is checked in the first round.
func TestFirstRoundChecksEveryoneWhenSavedIsDown(t *testing.T) {
	t.Parallel()
	db := &fakeSaved{m: map[string]Result{}, fail: errors.New("down")}
	h := &fakeHost{repos: []string{"acme/a", "acme/b"}}
	c := &fakeClock{now: runAt}
	r := &Runner{Host: h, Settings: fakeSettings{}, Saved: db, Parallel: 2}
	runFor(t, r, h, c, 1)
	got := slices.Clone(h.reads[:2])
	slices.Sort(got)
	if strings.Join(got, ",") != "acme/a,acme/b" {
		t.Fatalf("reads %v: want both checked", h.reads)
	}
}

// Without Start, the first round starts at a random point within a round.
func TestStartDefaultsToWithinOneRound(t *testing.T) {
	t.Parallel()
	r := &Runner{}
	for range 50 {
		if d := r.start(time.Minute); d < 0 || d >= time.Minute {
			t.Fatalf("start %s, want within [0, 1m)", d)
		}
	}
	if r.start(0) != 0 {
		t.Fatal("a round of 0 has no random start")
	}
}
