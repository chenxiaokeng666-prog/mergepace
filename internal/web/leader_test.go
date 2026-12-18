package web

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/duework"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/ghapp"
	"github.com/mergepace/mergepace/internal/store"
)

// offsetClock is a server's clock that a test moves on, safe to read from
// the server's goroutines.
type offsetClock struct {
	mu  sync.Mutex
	off time.Duration
}

func (c *offsetClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Now().Add(c.off)
}

func (c *offsetClock) set(d time.Duration) {
	c.mu.Lock()
	c.off = d
	c.mu.Unlock()
}

// leaderCopy is one server copy of a test on db: it checks pull requests
// (its own fake GitHub records what it posts) and leads through db.
func leaderCopy(t *testing.T, db *store.DB) (url string, app *Server, posts func() []string, clock *offsetClock) {
	t.Helper()
	return leaderCopyWith(t, db, nil)
}

// leaderCopyWith is leaderCopy with prep run on the server before it
// leads (its clock and settings are set by then).
func leaderCopyWith(t *testing.T, db *store.DB, prep func(*Server)) (url string, app *Server, posts func() []string, clock *offsetClock) {
	t.Helper()
	srv, app, h := mergeSite(t)
	app.App = ghapp.New(99, testAppKey(t), "http://unused.invalid")
	// Due already when queued (zero would mean the default): a settle waits
	// only for work due now, so a delay would let it return before the check.
	app.CheckDelay = -time.Nanosecond
	app.NoStartupChecks = true
	app.WebhookSecret = "s3cret"
	clock = &offsetClock{}
	app.Now = clock.now
	if prep != nil {
		prep(app)
	}
	app.LeadRepos(func(ctx context.Context, repo string) (LeadLock, bool, error) {
		l, ok, err := db.TryLeadLock(ctx, repo)
		if !ok {
			return nil, false, err
		}
		return l, true, nil
	}, func() Handoffs { return db })
	startChecks(t, app)
	return srv.URL, app, func() []string { h.mu.Lock(); defer h.mu.Unlock(); return slices.Clone(h.posted) }, clock
}

// requestsMode puts app in requests mode (#4904) with a due-work
// scheduler on db whose clock never moves: its jobs run when a test calls
// app.Due.RunDue, as a tick or a request's slice does.
func requestsMode(t *testing.T, app *Server, db *store.DB, holder string) {
	t.Helper()
	at := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	due, err := duework.New(db, duework.Options{Holder: holder, Now: func() time.Time { return at }, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	app.Background = duework.Requests
	app.Now = func() time.Time { return at }
	if err := app.UseDueWork(due); err != nil {
		t.Fatal(err)
	}
}

// ranJobs is the names of the jobs a RunDue ran.
func ranJobs(rep duework.Report) []string {
	var out []string
	for _, r := range rep.Ran {
		out = append(out, r.Job)
	}
	return out
}

// queueIdle says whether pull request pr of acme/app is neither waiting
// nor being checked on app.
func queueIdle(app *Server, pr int) bool {
	q := app.queue()
	q.mu.Lock()
	defer q.mu.Unlock()
	_, due := q.due[checkKey("acme/app", pr)]
	return !due && !q.running[checkKey("acme/app", pr)]
}

// #3953: two server copies on one database. Every decision for a
// repository is made on its leader: a check queued on the other copy and a
// webhook delivered to it are passed through the database and acted on by
// the leader, which alone posts. Once the leader stops, the other copy
// takes the work left waiting within a minute, rebuilds with the
// reconciler, and its first decision is the one the leader made.
func TestLeaderTwoCopies(t *testing.T) {
	t.Parallel()

	url := sharedURL(t)
	_, a, postsA, _ := leaderCopy(t, openShared(t, url))
	urlB, b, postsB, clockB := leaderCopy(t, openShared(t, url))
	ctx := context.Background()
	// A's poll (every pollEvery, when nothing listens) would take the work
	// passed to it on a slow runner before the test stops A; as with the
	// real listener, A takes it only when told, so the test drains it.
	a.HandoffsListening()
	runA, stopA := context.WithCancel(ctx)
	doneA := make(chan struct{})
	go func() {
		defer close(doneA)
		a.RunLeader(runA)
	}()
	t.Cleanup(func() { stopA(); <-doneA })

	// A takes the lead first: it checks #42 and posts.
	if got := a.leadOf(ctx, "acme/app"); got != leadHere {
		t.Fatalf("the first copy to ask doesn't lead: %v", got)
	}
	a.queueCheck("acme/app", 42)
	settleBackground(t, a)
	if len(postsA()) == 0 {
		t.Fatal("the leader made no decision")
	}
	first := postsA()[0]
	if got := b.leadOf(ctx, "Acme/App"); got != leadElsewhere {
		t.Fatalf("the other copy leads too: %v", got)
	}

	// A check queued on B (its result asked for again) is posted by A.
	b.forgetPosted("acme/app", 42)
	b.queueCheck("acme/app", 42)
	settleBackground(t, b)
	if !queueIdle(b, 42) {
		t.Fatal("B still holds the check it should have passed")
	}
	a.drainHandoffs(ctx)
	settleBackground(t, a)
	if len(postsA()) < 2 {
		t.Fatal("A didn't post the passed check")
	}

	// A webhook delivered to B is acted on by A, once.
	body := `{"action":"completed","repository":{"full_name":"acme/app","default_branch":"main"},` +
		`"workflow_run":{"id":9,"name":"go test","conclusion":"cancelled","event":"pull_request",` +
		`"run_started_at":"2026-11-01T10:00:00Z","updated_at":"2026-11-01T10:04:59Z","pull_requests":[` +
		`{"url":"https://api.github.com/repos/acme/app/pulls/3","number":3,"base":{"repo":{"url":"https://api.github.com/repos/acme/app"}}}]}}`
	if code := deliver(t, urlB, "workflow_run", body, sign("s3cret", body)); code != http.StatusAccepted {
		t.Fatalf("delivery to the other copy: %d, want 202 (passed to the leader)", code)
	}
	if got := kindEvents(b, events.TestsCancelled); len(got) != 0 {
		t.Fatalf("the other copy acted on the delivery: %+v", got)
	}
	a.drainHandoffs(ctx)
	if got := kindEvents(a, events.TestsCancelled); len(got) != 1 || got[0].PR != 3 {
		t.Fatalf("the leader's tests_cancelled: %+v, want one on PR 3", got)
	}
	a.drainHandoffs(ctx) // taken once
	if got := kindEvents(a, events.TestsCancelled); len(got) != 1 {
		t.Fatalf("the passed delivery was acted on %d times", len(got))
	}

	// Work passed while A leads, then A stops before taking it: B, looking
	// a little later (its next round, within a minute), takes the lead,
	// rebuilds and decides as A did.
	b.forgetPosted("acme/app", 42)
	b.queueCheck("acme/app", 42)
	settleBackground(t, b)
	if !queueIdle(b, 42) {
		t.Fatal("B still holds the check it should have passed")
	}
	stopA()
	<-doneA
	if a.leadsNow("acme/app") {
		t.Fatal("a stopped copy still leads")
	}
	if n := len(postsB()); n != 0 {
		t.Fatalf("the other copy posted %d results while it didn't lead", n)
	}
	// A's lock may be released a moment after it stops, so B looks again
	// (as its next rounds do) until it leads.
	clockB.set(handoffWaiting + time.Second)
	waitUntil(t, "the other copy to take the lead of a repository whose work waits", func() bool {
		b.leaderRound(ctx)
		return b.leadsNow("acme/app")
	})
	clockB.set(0)
	b.drainHandoffs(ctx)
	settleBackground(t, b)
	if len(postsB()) == 0 {
		t.Fatal("the new leader made no decision")
	}
	if got := postsB()[0]; got != first {
		t.Fatalf("the new leader's first decision %q, the old one's %q", got, first)
	}
}

// fakeLead is a leader lock for tests.
type fakeLead struct {
	mu       sync.Mutex
	held     bool
	unlocked bool
}

func (f *fakeLead) Held() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.held
}

func (f *fakeLead) Alive(context.Context) bool { return f.Held() }

func (f *fakeLead) Unlock() {
	f.mu.Lock()
	f.held, f.unlocked = false, true
	f.mu.Unlock()
}

func (f *fakeLead) lose() {
	f.mu.Lock()
	f.held = false
	f.mu.Unlock()
}

// fakeLeads plays the database for leading: who else leads (elsewhere),
// whether it can be reached (err), and the work passed.
type fakeLeads struct {
	mu        sync.Mutex
	elsewhere bool
	err       error
	locks     []*fakeLead
	passed    []store.Handoff
	passErr   error
	waiting   []string
}

func (f *fakeLeads) try(context.Context, string) (LeadLock, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case f.err != nil:
		return nil, false, f.err
	case f.elsewhere:
		return nil, false, nil
	}
	l := &fakeLead{held: true}
	f.locks = append(f.locks, l)
	return l, true, nil
}

func (f *fakeLeads) HandOff(_ context.Context, h store.Handoff, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.passErr != nil {
		return f.passErr
	}
	f.passed = append(f.passed, h)
	return nil
}

func (f *fakeLeads) TakeHandoffs(_ context.Context, _ []string, _ time.Time, n int) ([]store.Handoff, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.passed[:min(n, len(f.passed))]
	f.passed = slices.Clone(f.passed[len(out):])
	return out, nil
}

func (f *fakeLeads) HandoffRepos(context.Context, time.Time, time.Time, int) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.waiting), nil
}

func (f *fakeLeads) DropOldHandoffs(context.Context, time.Time) (int64, error) { return 0, nil }

func (f *fakeLeads) set(elsewhere bool, err error) {
	f.mu.Lock()
	f.elsewhere, f.err = elsewhere, err
	f.mu.Unlock()
}

func (f *fakeLeads) passedList() []store.Handoff {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.passed)
}

// wakeChecks makes the check loop look at its queue now.
func wakeChecks(app *Server) {
	select {
	case app.queue().wake <- struct{}{}:
	default:
	}
}

// fakeLeadSite is a copy checking pull requests that leads through f.
func fakeLeadSite(t *testing.T, f *fakeLeads) (*Server, func() []string) {
	t.Helper()
	_, app, h := mergeSite(t)
	app.App = ghapp.New(99, testAppKey(t), "http://unused.invalid")
	app.CheckDelay = time.Millisecond
	app.NoStartupChecks = true
	app.LeadRepos(f.try, func() Handoffs { return f })
	startChecks(t, app)
	return app, func() []string { h.mu.Lock(); defer h.mu.Unlock(); return slices.Clone(h.posted) }
}

// While whether this copy leads can't be told (the database), a check
// waits rather than being decided here or passed (fail closed); once it
// can, the leader decides.
func TestLeaderUnknownCheckWaits(t *testing.T) {
	t.Parallel()

	f := &fakeLeads{err: errors.New("database down")}
	app, posts := fakeLeadSite(t, f)
	app.queueCheck("acme/app", 42)
	q := app.queue()
	waitUntil(t, "the check to wait", func() bool {
		q.mu.Lock()
		defer q.mu.Unlock()
		j, ok := q.due[checkKey("acme/app", 42)]
		return ok && j.tries == 0 && j.at.After(app.Now().Add(checkBusyRetry/2))
	})
	if p := posts(); len(p) != 0 {
		t.Fatalf("decided while who leads was unknown: %v", p)
	}
	if p := f.passedList(); len(p) != 0 {
		t.Fatalf("passed while who leads was unknown: %+v", p)
	}
	f.set(false, nil)
	q.mu.Lock()
	j := q.due[checkKey("acme/app", 42)]
	j.at = app.Now()
	q.due[checkKey("acme/app", 42)] = j
	q.mu.Unlock()
	wakeChecks(app)
	waitUntil(t, "the leader to decide", func() bool { return len(posts()) > 0 })
}

// A check queued on a copy that doesn't lead is passed with whether it
// came from an event and must be posted even if unchanged, and isn't
// decided there; one that can't be passed waits here.
func TestLeaderPassesCheck(t *testing.T) {
	t.Parallel()

	f := &fakeLeads{elsewhere: true, passErr: errors.New("database down")}
	app, posts := fakeLeadSite(t, f)
	app.forgetPosted("acme/app", 42)
	app.queueCheck("acme/app", 42)
	q := app.queue()
	waitUntil(t, "the check to wait to be passed", func() bool {
		q.mu.Lock()
		defer q.mu.Unlock()
		j, ok := q.due[checkKey("acme/app", 42)]
		return ok && j.at.After(app.Now().Add(checkBusyRetry/2))
	})
	f.mu.Lock()
	f.passErr = nil
	f.mu.Unlock()
	q.mu.Lock()
	j := q.due[checkKey("acme/app", 42)]
	j.at = app.Now()
	q.due[checkKey("acme/app", 42)] = j
	q.mu.Unlock()
	wakeChecks(app)
	waitUntil(t, "the check to be passed", func() bool { return len(f.passedList()) == 1 })
	h := f.passedList()[0]
	if h.Kind != store.HandoffCheck || h.Repo != "acme/app" || h.PR != 42 || !h.FromEvent || !h.Force {
		t.Fatalf("passed %+v, want acme/app #42 from an event, forced", h)
	}
	if p := posts(); len(p) != 0 {
		t.Fatalf("a copy that doesn't lead decided: %v", p)
	}
	q.mu.Lock()
	force, _ := q.force.Get(checkKey("acme/app", 42))
	q.mu.Unlock()
	if force {
		t.Fatal("the forced post stayed here after it was passed")
	}
}

// Deliveries about installations, an organization, or a repository
// renamed, transferred or deleted are acted on where they arrive; those
// about a repository's own work go to its leader.
func TestPassesDelivery(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		event, action, repo string
		want                bool
	}{
		{"pull_request", "opened", "acme/app", true},
		{"workflow_run", "completed", "acme/app", true},
		{"repository", "edited", "acme/app", true},
		{"repository", "renamed", "acme/app", false},
		{"repository", "transferred", "acme/app", false},
		{"repository", "deleted", "acme/app", false},
		{"installation", "deleted", "acme/app", false},
		{"installation_repositories", "added", "acme/app", false},
		{"organization", "renamed", "acme/app", false},
		{"ping", "", "acme/app", false},
		{"pull_request", "opened", "", false},
	} {
		if got := passesDelivery(c.event, c.action, c.repo); got != c.want {
			t.Errorf("passesDelivery(%q, %q, %q) = %v, want %v", c.event, c.action, c.repo, got, c.want)
		}
	}
}

// A passed delivery the leader can't finish (busy: 503) is kept to try
// again later, with its tries counted; after the last try the brake holds
// its repository, as for a delivery dropped when busy (fail closed).
func TestLeaderRetriesPassedDelivery(t *testing.T) {
	t.Parallel()

	_, app, _ := mergeSite(t)
	app.WebhookSecret = "s3cret"
	app.hooks = make(chan struct{}) // no slot: every delivery is busy
	f := &fakeLeads{}
	app.LeadRepos(f.try, func() Handoffs { return f })
	body := `{"action":"opened","repository":{"full_name":"acme/app"},"pull_request":{"number":7}}`
	h := store.Handoff{Repo: "acme/app", Kind: store.HandoffWebhook, Event: "pull_request", Delivery: "d-1", Body: []byte(body), Created: app.Now()}
	ctx := context.Background()
	app.actOnHandoff(ctx, f, h)
	got := f.passedList()
	if len(got) != 1 || got[0].Tries != 1 || got[0].Delivery != "d-1" {
		t.Fatalf("kept %+v, want the delivery again with 1 try", got)
	}
	if _, held := app.deliveryHold("acme/app"); held {
		t.Fatal("the brake holds while the delivery is still to be tried")
	}
	h.Tries = handoffTries - 1
	f.mu.Lock()
	f.passed = nil
	f.mu.Unlock()
	app.actOnHandoff(ctx, f, h)
	if got := f.passedList(); len(got) != 0 {
		t.Fatalf("kept after the last try: %+v", got)
	}
	if _, held := app.deliveryHold("acme/app"); !held {
		t.Fatal("a passed delivery given up on doesn't hold the brake")
	}
}

// On shutdown a copy lets go of its leads first, so another copy takes
// over at once; a lead lost (its connection broke) is dropped at the next
// look and taken afresh when the lock is free again.
func TestLeaderLetsGo(t *testing.T) {
	t.Parallel()

	_, app, _ := mergeSite(t)
	f := &fakeLeads{}
	app.LeadRepos(f.try, func() Handoffs { return f })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		app.RunLeader(ctx)
	}()
	for i := range 2 {
		if got := app.leadOf(ctx, fmt.Sprintf("acme/app%d", i)); got != leadHere {
			t.Fatalf("lead %d: %v", i, got)
		}
	}
	f.mu.Lock()
	lost := f.locks[0]
	f.mu.Unlock()
	lost.lose()
	app.checkLeads(ctx)
	if app.leadsNow("acme/app0") || !app.leadsNow("acme/app1") {
		t.Fatalf("after a lost lock: leads app0 %v, app1 %v; want only app1", app.leadsNow("acme/app0"), app.leadsNow("acme/app1"))
	}
	if app.leadOf(ctx, "acme/app0") != leadHere {
		t.Fatal("a lost lead wasn't taken afresh")
	}
	cancel()
	<-done
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, l := range f.locks[1:] {
		if !l.unlocked {
			t.Errorf("lead %d kept after shutdown", i+1)
		}
	}
}

// A webhook delivery about a repository another copy leads is passed to
// it (202) and nothing is recorded here; while who leads can't be told,
// or passing fails, it is acted on here, as with one copy.
func TestWebhookPassedToLeader(t *testing.T) {
	t.Parallel()

	app, srv := boardServer(t)
	f := &fakeLeads{elsewhere: true}
	app.LeadRepos(f.try, func() Handoffs { return f })
	body := `{"action":"completed","repository":{"full_name":"acme/app","default_branch":"main"},` +
		`"workflow_run":{"id":9,"name":"go test","conclusion":"cancelled","event":"pull_request",` +
		`"run_started_at":"2026-11-01T10:00:00Z","updated_at":"2026-11-01T10:04:59Z","pull_requests":[` +
		`{"url":"https://api.github.com/repos/acme/app/pulls/3","number":3,"base":{"repo":{"url":"https://api.github.com/repos/acme/app"}}}]}}`
	if code := deliverAs(t, srv.URL, "d-passed", "workflow_run", body, sign("s3cret", body)); code != http.StatusAccepted {
		t.Fatalf("delivery: %d, want 202", code)
	}
	got := f.passedList()
	if len(got) != 1 || got[0].Kind != store.HandoffWebhook || got[0].Event != "workflow_run" || got[0].Delivery != "d-passed" || string(got[0].Body) != body {
		t.Fatalf("passed %+v", got)
	}
	if ev := kindEvents(app, events.TestsCancelled); len(ev) != 0 {
		t.Fatalf("recorded here: %+v", ev)
	}
	for _, c := range []struct {
		elsewhere bool
		err, pass error
	}{
		{false, errors.New("database down"), nil},
		{true, nil, errors.New("database down")},
	} {
		f.mu.Lock()
		f.elsewhere, f.err, f.passErr, f.passed = c.elsewhere, c.err, c.pass, nil
		f.mu.Unlock()
		before := len(kindEvents(app, events.TestsCancelled))
		// Another run, started later: not a redelivery.
		body := strings.NewReplacer(`"id":9`, fmt.Sprintf(`"id":%d`, 10+before),
			"T10:00:00Z", fmt.Sprintf("T10:0%d:00Z", 1+before)).Replace(body)
		if code := deliver(t, srv.URL, "workflow_run", body, sign("s3cret", body)); code != http.StatusNoContent {
			t.Fatalf("%+v: delivery %d, want 204 (acted on here)", c, code)
		}
		if n := len(kindEvents(app, events.TestsCancelled)); n != before+1 {
			t.Fatalf("%+v: not acted on here", c)
		}
	}
}

// On shutdown a lead isn't let go of while a check for its repository
// still runs on this copy; it is let go once the check ends (#4283), or
// when the shutdown limit is reached.
func TestLeaderLetsGoAfterChecks(t *testing.T) {
	t.Parallel()
	for _, limit := range []bool{false, true} {
		name := "check ends"
		if limit {
			name = "limit reached"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, app, _ := mergeSite(t)
			f := &fakeLeads{}
			app.LeadRepos(f.try, func() Handoffs { return f })
			cut := make(chan time.Time)
			app.leaders.after = func(time.Duration) <-chan time.Time { return cut }
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			for i := range 2 {
				if app.leadOf(ctx, fmt.Sprintf("acme/app%d", i)) != leadHere {
					t.Fatal("not leading")
				}
			}
			q := app.queue()
			q.mu.Lock()
			q.running[checkKey("acme/app0", 7)] = true
			q.mu.Unlock()
			done := make(chan struct{})
			go func() {
				defer close(done)
				app.letGoAfterChecks()
			}()
			unlocked := func(i int) bool {
				f.mu.Lock()
				l := f.locks[i]
				f.mu.Unlock()
				l.mu.Lock()
				defer l.mu.Unlock()
				return l.unlocked
			}
			// app1 has no running check: let go at once; app0 is kept.
			waitUntil(t, "app1 let go", func() bool { return unlocked(1) })
			select {
			case <-done:
				t.Fatal("returned while a check was running")
			default:
			}
			if unlocked(0) {
				t.Fatal("the lead was let go while its check was running")
			}
			if limit {
				cut <- time.Time{}
			} else {
				app.queue().mu.Lock()
				delete(q.running, checkKey("acme/app0", 7))
				app.queue().mu.Unlock()
				app.checkEnded()
			}
			<-done
			if !unlocked(0) {
				t.Fatal("the lead was kept after the check ended or the limit")
			}
		})
	}
}

// #4904: in requests mode no LISTEN connection, ticker or lock timer runs.
// Two copies on one database, the clock never moving: a delivery passed
// by one copy is acted on by the leader at its next tick or request (its
// copy-reads job), and the leader look is a job too.
func TestLeaderRequestsMode(t *testing.T) {
	t.Parallel()

	url := sharedURL(t)
	dbA, dbB := openShared(t, url), openShared(t, url)
	_, a, _, _ := leaderCopyWith(t, dbA, func(app *Server) { requestsMode(t, app, dbA, "copy-a") })
	urlB, b, _, _ := leaderCopyWith(t, dbB, func(app *Server) { requestsMode(t, app, dbB, "copy-b") })
	app := context.Background()
	if got := a.leadOf(app, "acme/app"); got != leadHere {
		t.Fatalf("the first copy to ask doesn't lead: %v", got)
	}
	body := `{"action":"completed","repository":{"full_name":"acme/app","default_branch":"main"},` +
		`"workflow_run":{"id":9,"name":"go test","conclusion":"cancelled","event":"pull_request",` +
		`"run_started_at":"2026-11-01T10:00:00Z","updated_at":"2026-11-01T10:04:59Z","pull_requests":[` +
		`{"url":"https://api.github.com/repos/acme/app/pulls/3","number":3,"base":{"repo":{"url":"https://api.github.com/repos/acme/app"}}}]}}`
	if code := deliver(t, urlB, "workflow_run", body, sign("s3cret", body)); code != http.StatusAccepted {
		t.Fatalf("delivery to the other copy: %d, want 202 (passed to the leader)", code)
	}
	// B's tick has nothing to act on: it leads nothing.
	// The delivery's own request may still be running B's reads job after
	// its slice (it holds the job's lease): wait for the slice to end.
	settleBackground(t, b)
	rep, err := b.Due.RunDue(app, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(ranJobs(rep), copyReadsJob+b.leaders.id) {
		t.Fatalf("the other copy's reads didn't run: %v", ranJobs(rep))
	}
	if got := kindEvents(b, events.TestsCancelled); len(got) != 0 || len(kindEvents(a, events.TestsCancelled)) != 0 {
		t.Fatal("a delivery was acted on before the leader's tick")
	}
	// The leader's next tick takes it, once, with the clock where it was.
	rep, err = a.Due.RunDue(app, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{copyReadsJob + a.leaders.id, leaderLookJob + a.leaders.id}
	if got := ranJobs(rep); !slices.Contains(got, want[0]) || !slices.Contains(got, want[1]) {
		t.Fatalf("the leader ran %v, want %v", got, want)
	}
	if got := kindEvents(a, events.TestsCancelled); len(got) != 1 || got[0].PR != 3 {
		t.Fatalf("the leader's tests_cancelled: %+v, want one on PR 3", got)
	}
	if _, err := a.Due.RunDue(app, time.Second); err != nil {
		t.Fatal(err)
	}
	if got := kindEvents(a, events.TestsCancelled); len(got) != 1 {
		t.Fatalf("the passed delivery was acted on %d times", len(got))
	}
}

// #4904: in requests mode RunLeader holds no timer or drain of its own:
// it returns the leads when it is stopped, and nothing is taken between
// requests.
func TestLeaderRequestsModeRunLeader(t *testing.T) {
	t.Parallel()

	db := openShared(t, sharedURL(t))
	_, a, _, _ := leaderCopyWith(t, db, func(app *Server) { requestsMode(t, app, db, "copy-a") })
	ctx := context.Background()
	if got := a.leadOf(ctx, "acme/app"); got != leadHere {
		t.Fatalf("lead: %v", got)
	}
	run, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.RunLeader(run)
	}()
	a.kickDrain()
	stop()
	<-done
	if a.leadsNow("acme/app") {
		t.Fatal("a stopped copy still leads")
	}
	if got := a.leadIdleFor(); got != requestsLeadIdle {
		t.Fatalf("idle lead kept for %v in requests mode", got)
	}
}

// #5033: a copy's reads job drops the due-work rows of copies that stopped
// (idle over an hour), never its own or a live copy's, and looks at most
// every copySweepEvery.
func TestStoppedCopyJobsDropped(t *testing.T) {
	t.Parallel()

	url := sharedURL(t)
	dbA, dbB := openShared(t, url), openShared(t, url)
	_, a, _, _ := leaderCopyWith(t, dbA, func(app *Server) { requestsMode(t, app, dbA, "copy-a") })
	_, b, _, _ := leaderCopyWith(t, dbB, func(app *Server) { requestsMode(t, app, dbB, "copy-b") })
	ctx := context.Background()
	// Both copies run their jobs at the fake clock's time.
	for _, app := range []*Server{a, b} {
		if _, err := app.Due.RunDue(ctx, time.Second); err != nil {
			t.Fatal(err)
		}
	}
	has := func(job string) bool {
		_, ok, err := dbA.DuePairOf(ctx, job, "")
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	bReads := copyReadsJob + b.leaders.id
	if !has(bReads) {
		t.Fatal("the other copy's reads row is missing before the sweep")
	}
	at := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

	// B last ran at `at`; 59 minutes later it still counts as live, and
	// A's own rows stay.
	a.dropStoppedCopyJobs(ctx, at.Add(59*time.Minute))
	if !has(bReads) {
		t.Fatal("a live copy's row was dropped")
	}
	// B is now idle for over an hour, but the last look was 6 minutes ago:
	// too soon to look again, so its rows stay.
	a.dropStoppedCopyJobs(ctx, at.Add(65*time.Minute))
	if !has(bReads) {
		t.Fatal("looked again before copySweepEvery passed")
	}
	// Over copySweepEvery after the last look: B's rows go, A's stay.
	a.dropStoppedCopyJobs(ctx, at.Add(70*time.Minute))
	if has(bReads) || has(leaderLookJob+b.leaders.id) {
		t.Fatal("a stopped copy's rows were kept")
	}
	if !has(copyReadsJob+a.leaders.id) || !has(leaderLookJob+a.leaders.id) {
		t.Fatal("this copy's own rows were dropped")
	}
}
