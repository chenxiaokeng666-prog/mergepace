package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
	"github.com/mergepace/mergepace/internal/github"
)

// The lookup of a commit's pull requests, after CI changed, counts under the
// caller "merge check", not "webhook" or "other".
func TestQueueCommitChecksNamesItsCaller(t *testing.T) {
	t.Parallel()

	app, _ := checkSite(t, "", "")
	gh := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `[]`)
	}))
	t.Cleanup(gh.Close)
	app.GitHub.BaseURL = gh.URL
	app.queueCommitChecks("acme/app", "abc123")
	waitLookups(t, app)
	for _, u := range app.GitHub.Usage() {
		if u.Calls["merge check"] == 1 && u.Calls["webhook"] == 0 && u.Calls["other"] == 0 {
			return
		}
	}
	t.Fatalf("GitHub calls by caller: %+v, want one under \"merge check\"", app.GitHub.Usage())
}

// A burst of CI status events on one commit makes one lookup of its pull
// requests, each event still queueing their checks; after commitPullsFor,
// the next event looks again.
func TestQueueCommitChecksKeepsTheLookup(t *testing.T) {
	t.Parallel()

	app, lookups, move := commitSite(t, "")
	for range 5 {
		app.queueCommitChecks("acme/app", "c1")
	}
	waitLookups(t, app)
	if n := lookups(); n != 1 || !queuedPR(app, 42) {
		t.Fatalf("five events: %d lookups, want 1 and #42 queued", n)
	}
	move(commitPullsFor - time.Second)
	app.queueCommitChecks("acme/app", "c1")
	waitLookups(t, app)
	if n := lookups(); n != 1 || !queuedPR(app, 42) {
		t.Fatalf("an event soon after: %d lookups, want 1 and #42 queued from the kept lookup", n)
	}
	move(time.Second)
	app.queueCommitChecks("acme/app", "c1")
	waitLookups(t, app)
	if n := lookups(); n != 2 || !queuedPR(app, 42) {
		t.Fatalf("after %v: %d lookups, want 2 and #42 queued", commitPullsFor, n)
	}
}

// A lookup that fails isn't kept: the next event looks again.
func TestQueueCommitChecksForgetsAFailedLookup(t *testing.T) {
	t.Parallel()

	app, _ := checkSite(t, "", "")
	var n atomic.Int32
	gh := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) <= githubtest.Attempts { // every attempt of the first call
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		io.WriteString(w, `[{"number":42,"state":"open","head":{"sha":"c1"}}]`)
	}))
	t.Cleanup(gh.Close)
	app.GitHub.BaseURL = gh.URL
	app.GitHub.HTTP = gh.Client()
	app.queueCommitChecks("acme/app", "c1")
	waitLookups(t, app)
	if queuedPR(app, 42) {
		t.Fatal("queued from a failed lookup")
	}
	first := n.Load()
	app.queueCommitChecks("acme/app", "c1")
	waitLookups(t, app)
	if n.Load() == first || !queuedPR(app, 42) {
		t.Fatalf("after a failed lookup: %d calls (was %d), #42 not queued", n.Load(), first)
	}
}

// A lookup that finds no pull request isn't kept: CI reports on a commit
// before its pull request is opened (or linked to the new head), and the
// next event on that commit still queues the pull request.
func TestQueueCommitChecksLooksAgainAfterNone(t *testing.T) {
	t.Parallel()

	app, _ := checkSite(t, "", "")
	var opened atomic.Bool
	var n atomic.Int32
	gh := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/acme/app/commits/c1/pulls" {
			n.Add(1)
			if opened.Load() {
				io.WriteString(w, `[{"number":42,"state":"open","head":{"sha":"c1"}}]`)
				return
			}
		}
		io.WriteString(w, `[]`)
	}))
	t.Cleanup(gh.Close)
	app.GitHub.BaseURL = gh.URL
	var mu sync.Mutex
	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	app.Now = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	app.queueCommitChecks("acme/app", "c1") // CI pending, no pull request yet
	waitLookups(t, app)
	if queuedPR(app, 42) {
		t.Fatal("#42 queued before it was opened")
	}
	opened.Store(true)
	mu.Lock()
	now = now.Add(3 * time.Minute) // well within commitPullsFor
	mu.Unlock()
	app.queueCommitChecks("acme/app", "c1") // CI finished
	waitLookups(t, app)
	if got := n.Load(); got != 2 || !queuedPR(app, 42) {
		t.Fatalf("after the pull request opened: %d lookups (want 2), #42 not queued", got)
	}
}

// A check deciding a pull request on a head adds it to that commit's kept
// lookup, so a lookup made before the pull request showed up still queues
// it; a lookup in flight, or a commit not kept, is left alone.
func TestNotePullHeadCorrectsAKeptLookup(t *testing.T) {
	t.Parallel()

	app, _, _ := commitSite(t, "")
	q := app.queue()
	now := app.Now()
	q.mu.Lock()
	q.keepCommitLocked("acme/app@c1", commitPulls{at: now, prs: []int{7}}, now)
	q.keepCommitLocked("acme/app@c2", commitPulls{at: now, busy: true}, now)
	q.notePullHeadLocked("Acme/App", "c1", 42)
	q.notePullHeadLocked("acme/app", "c1", 42) // listed once
	q.notePullHeadLocked("acme/app", "c2", 42)
	q.notePullHeadLocked("acme/app", "c3", 42)
	q.notePullHeadLocked("acme/app", "", 42)
	c1, c2 := q.commits["acme/app@c1"], q.commits["acme/app@c2"]
	_, c3 := q.commits["acme/app@c3"]
	n := len(q.commits)
	q.mu.Unlock()
	if !slices.Equal(c1.prs, []int{7, 42}) || len(c2.prs) != 0 || c3 || n != 2 {
		t.Fatalf("c1 %v (want [7 42]), c2 %v (want none), c3 kept %v, %d kept", c1.prs, c2.prs, c3, n)
	}
	app.queueCommitChecks("acme/app", "c1")
	if !queuedPR(app, 42) {
		t.Fatal("the kept lookup didn't queue #42")
	}
}

// The commits kept stay within checkQueued: the oldest goes first.
func TestQueueCommitChecksKeepsFewCommits(t *testing.T) {
	t.Parallel()

	app, _, move := commitSite(t, "")
	q := app.queue()
	q.mu.Lock()
	for i := range checkQueued {
		q.keepCommitLocked(fmt.Sprintf("acme/app@s%d", i), commitPulls{at: app.Now()}, app.Now())
		move(time.Millisecond)
	}
	q.keepCommitLocked("acme/app@new", commitPulls{at: app.Now()}, app.Now())
	_, oldest := q.commits["acme/app@s0"]
	_, newest := q.commits["acme/app@new"]
	n := len(q.commits)
	q.mu.Unlock()
	if n != checkQueued || oldest || !newest {
		t.Fatalf("%d kept (want %d), oldest kept %v, new kept %v", n, checkQueued, oldest, newest)
	}
}

// Below the 5% reserve, other calls wait, but a CI status event still
// finds its commit's pull requests and queues their checks.
func TestQueueCommitChecksBelowTheReserve(t *testing.T) {
	t.Parallel()

	app, lookups, _ := commitSite(t, "100") // 2% of 5000 left
	ctx := context.Background()
	if _, err := app.GitHub.PullsForCommit(ctx, "acme", "app", "other"); err != nil {
		t.Fatal(err) // the first call: the budget isn't known yet
	}
	var be *github.BudgetError
	if _, err := app.GitHub.PullsForCommit(ctx, "acme", "app", "other"); !errors.As(err, &be) {
		t.Fatalf("a normal call below the reserve: %v, want it held", err)
	}
	app.queueCommitChecks("acme/app", "c1")
	waitLookups(t, app)
	if n := lookups(); n != 1 || !queuedPR(app, 42) {
		t.Fatalf("below the reserve: %d lookups, want 1 and #42 queued", n)
	}
}

// With every lookup slot busy, a CI status event isn't dropped: its commit
// is looked up as soon as a slot frees, not at the next sweep. A burst on
// one head while busy makes one read.
func TestQueueCommitChecksWaitsForASlot(t *testing.T) {
	t.Parallel()

	app, lookups, _ := commitSite(t, "")
	q := app.queue()
	for range cap(q.lookups) {
		q.lookups <- struct{}{} // every slot busy
	}
	for range 5 {
		app.queueCommitChecks("acme/app", "c1")
	}
	q.mu.Lock()
	waiting := len(q.waiting)
	q.mu.Unlock()
	if n := lookups(); n != 0 || waiting != 1 || queuedPR(app, 42) {
		t.Fatalf("busy: %d lookups (want 0), %d waiting (want 1), #42 queued %v", n, waiting, queuedPR(app, 42))
	}
	<-q.lookups // a slot frees
	app.drainLookups()
	for range cap(q.lookups) - 1 {
		<-q.lookups // the others free too
	}
	waitLookups(t, app)
	if n := lookups(); n != 1 || !queuedPR(app, 42) {
		t.Fatalf("after a slot freed: %d lookups, want 1 and #42 queued", n)
	}
}

// The commits waiting for a slot stay within checkQueued: the oldest goes.
func TestQueueCommitChecksWaitingIsCapped(t *testing.T) {
	t.Parallel()

	app, _, _ := commitSite(t, "")
	q := app.queue()
	for range cap(q.lookups) {
		q.lookups <- struct{}{}
	}
	for i := range checkQueued + 5 {
		app.queueCommitChecks("acme/app", fmt.Sprintf("s%d", i))
	}
	q.mu.Lock()
	n, first := len(q.waiting), q.waiting[0].sha
	q.mu.Unlock()
	if n != checkQueued || first != "s5" {
		t.Fatalf("%d waiting (want %d), oldest %q (want s5)", n, checkQueued, first)
	}
}

// A sweep reset (the facts read forgotten at repoSweepMax) keeps a
// repository's existing notBefore instead of drawing a new one.
func TestSweepFactsResetKeepsNotBefore(t *testing.T) {
	t.Parallel()

	app, _, _ := sweepFixture(t, map[string]int{"acme/new": 1})
	t0 := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { return t0 }
	app.KeepSweepFacts(newFakeSweepFacts())
	q := app.queue()
	q.mu.Lock()
	q.facts.start = func(time.Duration) time.Duration { return 6 * time.Minute }
	q.mu.Unlock()
	app.loadSweepFacts(context.Background(), "acme/new")
	q.mu.Lock()
	q.facts.read = nil // the reset
	q.facts.start = func(time.Duration) time.Duration { return 40 * time.Minute }
	q.mu.Unlock()
	app.loadSweepFacts(context.Background(), "acme/new")
	q.mu.Lock()
	got := q.paces["acme/new"].notBefore
	q.mu.Unlock()
	if !got.Equal(t0.Add(6 * time.Minute)) {
		t.Fatalf("notBefore after a reset: %v, want %v kept", got, t0.Add(6*time.Minute))
	}
}
