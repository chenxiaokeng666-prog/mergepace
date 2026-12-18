package web

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/levels"
	"github.com/mergepace/mergepace/internal/store"
)

// #2758: a decision begun before CI changed (or the pull request, or the
// rules) isn't kept when it ends after: it may have read CI as it was, and
// the Rules page would show "Tests not passing" after CI passed.
func TestKeepAnswerBegunBeforeDrop(t *testing.T) {
	t.Parallel()

	clock := time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC)
	app := &Server{Now: func() time.Time { return clock }}
	begin := clock
	clock = clock.Add(time.Minute) // CI passes while the decision reads
	app.dropHeadAnswers("acme/app", "abc")
	app.keepAnswer(mergeAnswer{Repo: "acme/app", PR: 1, Head: "abc", Checked: begin, CI: github.ChecksPending})
	if _, _, ok := app.keptDecision("acme/app", 1); ok {
		t.Error("a decision begun before its head's CI changed was kept")
	}
	app.dropAnswer("acme/app", 2)
	app.keepAnswer(mergeAnswer{Repo: "acme/app", PR: 2, Head: "def", Checked: begin})
	if _, _, ok := app.keptDecision("acme/app", 2); ok {
		t.Error("a decision begun before its pull request changed was kept")
	}
	app.dropAnswers("acme/app")
	app.keepAnswer(mergeAnswer{Repo: "Acme/App", PR: 3, Head: "ghi", Checked: begin})
	if _, _, ok := app.keptDecision("acme/app", 3); ok {
		t.Error("a decision begun before the rules were saved was kept")
	}
	// One begun after the drop is kept, and so is another pull request's.
	app.keepAnswer(mergeAnswer{Repo: "acme/app", PR: 1, Head: "abc", Checked: clock, CI: github.ChecksPassing})
	if a, _, ok := app.keptDecision("acme/app", 1); !ok || a.CI != github.ChecksPassing {
		t.Errorf("a decision begun after the change: kept %v, CI %v", ok, a.CI)
	}
	app.keepAnswer(mergeAnswer{Repo: "other/repo", PR: 1, Head: "abc", Checked: begin})
	if _, _, ok := app.keptDecision("other/repo", 1); !ok {
		t.Error("another repository's decision was refused")
	}
}

// Too many drops remembered: they are forgotten and what began before is
// refused, never kept stale.
func TestKeptDropsFloor(t *testing.T) {
	t.Parallel()

	var d keptDrops
	t0 := time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC)
	for i := 0; i <= keptDropsMax; i++ {
		d.note(checkKey("acme/app", i), false, t0)
	}
	if n := len(d.pr) + len(d.head); n > keptDropsMax {
		t.Fatalf("%d drops remembered, want at most %d", n, keptDropsMax)
	}
	if !d.stale("acme/app", 5, "h", t0.Add(-time.Second)) {
		t.Error("a decision begun before the forgotten drops wasn't refused")
	}
	if d.stale("acme/app", 5, "h", t0) {
		t.Error("a decision begun at the floor was refused")
	}
}

// Each posted merge rules check result records the settings version it was
// decided with, and a change at any level posts it again with the new one
// (#209).
func TestPostedCheckRecordsSettingsVersion(t *testing.T) {
	t.Parallel()

	app, _ := checkSite(t, "", "")
	fl := &fakeLevels{version: 1}
	app.levelsRepoOf = func(context.Context, string, repoIDRead) (store.Repository, error) {
		return store.Repository{Host: "github.com", OwnerID: "5", RepoID: "9", OwnerLogin: "acme", Name: "acme/app"}, nil
	}
	app.UseLevels(func(context.Context) bool { return true }, func() LevelsStore { return fl })
	posted := func() string {
		t.Helper()
		q := app.queue()
		q.mu.Lock()
		defer q.mu.Unlock()
		return q.last[checkKey("acme/app", 42)].settings
	}
	if how := app.postCheckNow(context.Background(), "acme/app", 42); how != checkPostOK {
		t.Fatalf("posted: %v, want checkPostOK", how)
	}
	first := posted()
	if first == "" {
		t.Fatal("the posted check recorded no settings version")
	}
	fl.set(&fl.org, levelsOrg, levels.Merge, levels.Entry{Value: levelsNever})
	app.LevelsChanged()
	if how := app.postCheckNow(context.Background(), "acme/app", 42); how != checkPostOK {
		t.Fatalf("posted after a change: %v, want checkPostOK", how)
	}
	if second := posted(); second == "" || second == first {
		t.Fatalf("after a change: %q (was %q), want the new version", second, first)
	}
}

// Since when a conflict, stopped CI or an allowed decision has been seen on
// a head survives a restart (the memory empty, the events kept), so a stuck
// pull request shows on time right after an update (#2848). A new head
// starts over, and a head where it has gone clears it.
func TestFirstSeenSurvivesRestart(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct{ conflict, ci, allowed bool }{
		"merge conflict":        {conflict: true},
		"CI stopped":            {ci: true},
		"approved, not merged":  {allowed: true},
		"all three at the same": {conflict: true, ci: true, allowed: true},
	} {
		app, _ := checkSite(t, "in_progress", "")
		t0 := time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC)
		at := func(c1, c2, c3 time.Time) []time.Time { return []time.Time{c1, c2, c3} }
		seen := func(head string, conflict, ci, allowed bool, now time.Time) []time.Time {
			a, b, d := app.firstSeen("acme/app", 42, head, conflict, ci, allowed, time.Time{}, now)
			return at(a, b, d)
		}
		want := func(on bool, t time.Time) []time.Time {
			var out []time.Time
			for _, seen := range []bool{c.conflict, c.ci, c.allowed} {
				if seen && on {
					out = append(out, t)
				} else {
					out = append(out, time.Time{})
				}
			}
			return out
		}
		eq := func(got, want []time.Time) bool {
			for i := range got {
				if !got[i].Equal(want[i]) {
					return false
				}
			}
			return true
		}
		forget := func() { // a restart: nothing in memory, the events stay
			q := app.queue()
			q.mu.Lock()
			q.since = nil
			q.mu.Unlock()
		}
		if got := seen("aaa", c.conflict, c.ci, c.allowed, t0); !eq(got, want(true, t0)) {
			t.Fatalf("%s: first seen %v, want %v", name, got, want(true, t0))
		}
		forget()
		now := t0.Add(40 * time.Minute)
		if got := seen("aaa", c.conflict, c.ci, c.allowed, now); !eq(got, want(true, t0)) {
			t.Errorf("%s: after a restart %v, want since %v", name, got, t0)
		}
		forget()
		if got := seen("bbb", c.conflict, c.ci, c.allowed, now); !eq(got, want(true, now)) {
			t.Errorf("%s: a new head %v, want since %v", name, got, now)
		}
		forget()
		later := now.Add(10 * time.Minute)
		if got := seen("bbb", false, false, false, later); !eq(got, want(false, later)) {
			t.Errorf("%s: gone %v, want none", name, got)
		}
		forget()
		again := later.Add(10 * time.Minute)
		if got := seen("bbb", c.conflict, c.ci, c.allowed, again); !eq(got, want(true, again)) {
			t.Errorf("%s: back after it went %v, want since %v", name, got, again)
		}
	}
}

// A stop counts from when the run was cancelled, when that is known and
// earlier than the first decision that saw it; an unknown or future time
// changes nothing (#6661).
func TestFirstSeenStoppedFromTheCancel(t *testing.T) {
	t.Parallel()

	app, _ := checkSite(t, "in_progress", "")
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	cancel := now.Add(-3 * time.Hour)
	_, got, _ := app.firstSeen("acme/app", 7, "aaa", false, true, false, cancel, now)
	if !got.Equal(cancel) {
		t.Fatalf("stopped since %v, want the cancel %v", got, cancel)
	}
	// A later decision keeps it.
	_, got, _ = app.firstSeen("acme/app", 7, "aaa", false, true, false, time.Time{}, now.Add(time.Hour))
	if !got.Equal(cancel) {
		t.Fatalf("later decision: %v, want %v", got, cancel)
	}
	// Not known: from the first decision. In the future: the same.
	for name, from := range map[string]time.Time{"unknown": {}, "future": now.Add(time.Hour)} {
		_, got, _ = app.firstSeen("acme/app", 8, "bbb", false, true, false, from, now)
		if !got.Equal(now) {
			t.Fatalf("%s: stopped since %v, want %v", name, got, now)
		}
	}
}
