package web

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

// A full mergeTried starts over without ending a repository's "off" pause
// (after GitHub refused a merge for a missing permission) early (#698).
func TestMergeTriedFullKeepsOffPauses(t *testing.T) {
	t.Parallel()

	app, h := approvedSite(t, true)
	h.mu.Lock()
	h.mergeErr = http.StatusForbidden
	h.mu.Unlock()
	app.runCheck(context.Background(), "acme/app", 42, 0)
	app.mu.Lock()
	for i := len(app.mergeTried); i < mergeTriedMax; i++ {
		app.mergeTried[fmt.Sprintf("other/r#%d@x", i)] = app.Now()
	}
	app.mu.Unlock()
	app.mergeAllowed(context.Background(), mergeAnswer{Repo: "acme/app", PR: 42, Head: "def456", CI: "passing",
		Decision: mergeAnswerAllowed(), byAgent: true, changesKnown: true, tasks: []string{"claude/x"}})
	if got := merges(h); len(got) != 1 {
		t.Fatalf("the pause ended when the map started over: %v", got)
	}
	app.mu.Lock()
	n := len(app.mergeTried)
	app.mu.Unlock()
	if n != 1 {
		t.Fatalf("%d entries after starting over, want only the pause", n)
	}
}

// Starting over keeps only pauses that still run, at most mergeOffMax of
// them, the latest first.
func TestKeepOffPauses(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	tried := map[string]time.Time{
		"acme/app#1@abc":           now,
		mergeOffPrefix + "old/r":   now.Add(-mergeOffFor),
		mergeOffPrefix + "fresh/r": now.Add(-time.Minute),
	}
	got := keepOffPauses(tried, now)
	if len(got) != 1 || !got[mergeOffPrefix+"fresh/r"].Equal(now.Add(-time.Minute)) {
		t.Fatalf("kept %v", got)
	}
	many := map[string]time.Time{}
	for i := 0; i < mergeOffMax+10; i++ {
		many[fmt.Sprintf("%sr/%d", mergeOffPrefix, i)] = now.Add(-time.Duration(i) * time.Second)
	}
	got = keepOffPauses(many, now)
	if len(got) != mergeOffMax {
		t.Fatalf("kept %d pauses, want %d", len(got), mergeOffMax)
	}
	if _, ok := got[mergeOffPrefix+"r/0"]; !ok {
		t.Fatal("the latest pause was dropped")
	}
	if _, ok := got[fmt.Sprintf("%sr/%d", mergeOffPrefix, mergeOffMax+9)]; ok {
		t.Fatal("the oldest pause was kept")
	}
	if got := keepOffPauses(nil, now); got == nil || len(got) != 0 {
		t.Fatalf("from nil: %v", got)
	}
}

// Paused (#724): Mergepace merges nothing; after the resume it merges.
func TestMergepaceMergesNothingWhilePaused(t *testing.T) {
	t.Parallel()

	app, h := approvedSite(t, true)
	ok := mergeAnswer{Repo: "acme/app", PR: 42, Head: "abc123", CI: "passing", Decision: mergeAnswerAllowed(), byAgent: true, changesKnown: true, tasks: []string{"claude/x"}}
	if _, err := app.setPause("acme/app", "octo", time.Time{}, mayPause); err != nil {
		t.Fatal(err)
	}
	app.mergeAllowed(context.Background(), ok)
	if got := merges(h); len(got) != 0 {
		t.Fatalf("merged while paused: %v", got)
	}
	if _, err := app.resume("acme/app", "admin"); err != nil {
		t.Fatal(err)
	}
	app.mergeAllowed(context.Background(), ok)
	if got := merges(h); len(got) != 1 {
		t.Fatalf("after resuming: %v", got)
	}
}

// heldLine is acme/app#42's line in repo_status's held list, "" when
// there is none.
func heldLine(t *testing.T, app *Server) string {
	t.Helper()
	st, err := app.Router.Status(context.Background(), "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range app.statusFor(context.Background(), "acme/app", st).Held {
		if strings.HasPrefix(l, "#42 ") {
			return l
		}
	}
	return ""
}

// queuedAt is when acme/app#42's next check is queued, zero when none is.
func queuedAt(app *Server) time.Time {
	q := app.queue()
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.due[checkKey("acme/app", 42)].at
}

// A decision that can be merged now merges also when the server restarts
// between the decision and the merge (#3543): the first copy's merge
// didn't reach GitHub; the new copy's first check comes while its saved
// settings still load, so it can't merge yet. Each says why in
// repo_status's held and queues a check of its own, since no event comes
// for either; the queued check merges that commit.
func TestMergepaceMergesAfterARestart(t *testing.T) {
	t.Parallel()

	app, h := approvedSite(t, true)
	now := time.Now()
	app.Now = func() time.Time { return now }
	h.mu.Lock()
	h.mergeErr = http.StatusBadGateway
	h.mu.Unlock()
	app.runCheck(context.Background(), "acme/app", 42, 0)
	if got := merges(h); len(got) != 1 {
		t.Fatalf("first copy: %v", got)
	}
	if l := heldLine(t, app); !strings.Contains(l, heldUnreachedWhy) || !strings.Contains(l, "checks again at "+sinceText(now.Add(mergeSoon), now)) {
		t.Fatalf("first copy's held line: %q", l)
	}
	if at := queuedAt(app); !at.Equal(now.Add(mergeSoon)) {
		t.Fatalf("first copy queued a check at %v, want %v", at, now.Add(mergeSoon))
	}

	// The restart: a new copy, its saved settings still loading.
	app, h = approvedSite(t, true)
	app.Now = func() time.Time { return now }
	var ready atomic.Bool
	app.SettingsReady = ready.Load
	app.runCheck(context.Background(), "acme/app", 42, 0)
	if got := merges(h); len(got) != 0 {
		t.Fatalf("merged while settings load: %v", got)
	}
	if l := heldLine(t, app); !strings.Contains(l, heldPauseWhy) {
		t.Fatalf("held line while settings load: %q", l)
	}
	if at := queuedAt(app); !at.Equal(now.Add(mergeSoon)) {
		t.Fatalf("queued a check at %v, want %v", at, now.Add(mergeSoon))
	}
	ready.Store(true)
	now = now.Add(mergeSoon)
	app.runCheck(context.Background(), "acme/app", 42, 0) // the queued check
	if got := merges(h); !reflect.DeepEqual(got, []string{"PUT squash abc123"}) {
		t.Fatalf("after settings loaded: %v", got)
	}
	if l := heldLine(t, app); l != "" {
		t.Fatalf("held after the merge: %q", l)
	}
}

// A hold no event lifts is checked again as long after as it has been
// held, from a minute up to mergeRetryAfter, and only for
// mergeHeldRecheckFor; then the sweep and events take over.
func TestHeldRecheckAtBacksOff(t *testing.T) {
	t.Parallel()

	app, _ := approvedSite(t, true)
	now := time.Now()
	ans := mergeAnswer{Repo: "acme/app", PR: 42, Head: "abc123"}
	for _, c := range []struct {
		after, want time.Duration // since first held; wait until the check
	}{{0, mergeSoon}, {30 * time.Second, mergeSoon}, {4 * time.Minute, 4 * time.Minute}, {time.Hour, mergeRetryAfter}} {
		if got := app.heldRecheckAt(ans, now.Add(c.after)); !got.Equal(now.Add(c.after + c.want)) {
			t.Errorf("held %v: next check at +%v, want +%v", c.after, got.Sub(now.Add(c.after)), c.want)
		}
	}
	if got := app.heldRecheckAt(ans, now.Add(mergeHeldRecheckFor)); !got.IsZero() {
		t.Errorf("after %v: still queued at %v", mergeHeldRecheckFor, got)
	}
	// A new head starts over.
	if got := app.heldRecheckAt(mergeAnswer{Repo: "acme/app", PR: 42, Head: "def456"}, now.Add(mergeHeldRecheckFor)); !got.Equal(now.Add(mergeHeldRecheckFor + mergeSoon)) {
		t.Errorf("new head: next check at %v", got)
	}
}

// When the merge brake stops Mergepace's own merge of a pull request the
// rules allow, repo_status's held says which hold and until when (#3543):
// the merges-per-hour cap with when the hour has room, the hold after a
// dropped delivery with when it ends. Neither queues a check of its own
// (brakeRecheck looks once the brake lifts) nor reads the git host.
func TestMergeHeldSaysTheBrakeAndUntilWhen(t *testing.T) {
	t.Parallel()

	app, h := approvedSite(t, true)
	setBrake(t, app, 2, "")
	now := time.Now()
	app.Now = func() time.Time { return now }
	app.Events.Add(events.Event{At: now.Add(-50 * time.Minute), Repo: "acme/app", Kind: events.PRMerged, PR: 40, Detail: "agent claude/a"})
	app.Events.Add(events.Event{At: now.Add(-20 * time.Minute), Repo: "acme/app", Kind: events.PRMerged, PR: 41, Detail: "agent claude/b"})
	app.runCheck(context.Background(), "acme/app", 42, 0)
	if got := merges(h); len(got) != 0 {
		t.Fatalf("merged over the cap: %v", got)
	}
	want := "#42 can be merged, but Mergepace doesn't merge it yet: Mergepace merges at most 2 pull requests an hour here, and 2 merged in the last hour. It can merge again from " + sinceText(now.Add(10*time.Minute), now) + "."
	if l := heldLine(t, app); l != want {
		t.Fatalf("cap:\n got %q\nwant %q", l, want)
	}
	if at := queuedAt(app); !at.IsZero() {
		t.Fatalf("the cap queued a check at %v", at)
	}

	app, h = approvedSite(t, true)
	app.Now = func() time.Time { return now }
	app.noteDroppedDelivery("acme/app")
	app.runCheck(context.Background(), "acme/app", 42, 0)
	if got := merges(h); len(got) != 0 {
		t.Fatalf("merged during the hold: %v", got)
	}
	if l := heldLine(t, app); !strings.Contains(l, "too busy to take an update from GitHub") || !strings.Contains(l, "It merges again from "+sinceText(now.Add(dropHeldFor), now)+".") {
		t.Fatalf("dropped delivery: %q", l)
	}
}
