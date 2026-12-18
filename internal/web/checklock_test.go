package web

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/ghapp"
)

// fakeCheckLock plays the database's per pull request check lock (#920):
// busy while another server copy checks, or unreadable.
type fakeCheckLock struct {
	mu       sync.Mutex
	busy     bool
	err      error
	asked    int
	unlocked int
}

func (f *fakeCheckLock) lock(_ context.Context, repo string, pr int) (func(), bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked++
	if f.err != nil {
		return nil, false, f.err
	}
	if f.busy {
		return nil, false, nil
	}
	return func() { f.mu.Lock(); f.unlocked++; f.mu.Unlock() }, true, nil
}

func (f *fakeCheckLock) set(busy bool, err error) {
	f.mu.Lock()
	f.busy, f.err = busy, err
	f.mu.Unlock()
}

func (f *fakeCheckLock) counts() (asked, unlocked int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.asked, f.unlocked
}

// checkLockSite runs the merge check loop with lock f.
func checkLockSite(t *testing.T, f *fakeCheckLock) (*Server, func() []string) {
	t.Helper()
	_, app, h := mergeSite(t)
	key := testAppKey(t)
	app.App = ghapp.New(99, key, "http://unused.invalid")
	app.CheckDelay = time.Millisecond
	app.NoStartupChecks = true
	app.LockChecks(f.lock)
	startChecks(t, app)
	return app, func() []string { h.mu.Lock(); defer h.mu.Unlock(); return append([]string(nil), h.posted...) }
}

// startChecks runs the merge check loop until the test ends. The cleanup
// stops it and waits until its checks, and the listings they start, have
// finished, so no background work reaches the next test or the closed
// fake GitHub (#3823). Register it after the test's server, so it runs
// before the server closes.
func startChecks(t *testing.T, app *Server) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		app.StartChecks(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
		// Not q.running: when the context ends while ready jobs wait for
		// a slot, StartChecks can return with them still marked running
		// (#4030). Their listings and the background work are what must
		// end before the server closes.
		q := app.queue()
		waitUntil(t, "the merge checks to finish", func() bool {
			q.mu.Lock()
			defer q.mu.Unlock()
			return len(q.listing) == 0
		})
		app.waitBackground()
	})
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	// No clock: what is waited for ends when the server's work gets its
	// turn. The count only ends a hang with a message.
	for range spinLimit {
		if cond() {
			return
		}
		runtime.Gosched()
	}
	t.Fatalf("gave up waiting for %s", what)
}

// While another server copy checks the pull request, this copy posts
// nothing and decides again later, without counting a failure; once the
// lock is free it checks, posts once and lets go of the lock.
func TestMergeCheckOneCopyPerPR(t *testing.T) {
	t.Parallel()

	f := &fakeCheckLock{busy: true}
	app, posts := checkLockSite(t, f)
	app.queueCheck("acme/app", 42)
	waitUntil(t, "the lock to be asked", func() bool { a, _ := f.counts(); return a > 0 })
	q := app.queue()
	waitUntil(t, "the check to wait for the other copy", func() bool {
		q.mu.Lock()
		defer q.mu.Unlock()
		j, ok := q.due[checkKey("acme/app", 42)]
		return ok && j.tries == 0 && j.at.After(app.Now().Add(checkBusyRetry/2))
	})
	if p := posts(); len(p) != 0 {
		t.Fatalf("posted while another copy checked it: %v", p)
	}
	f.set(false, nil)
	app.queueCheck("acme/app", 42)
	waitUntil(t, "the check to be posted", func() bool { return len(posts()) > 0 })
	waitUntil(t, "the lock to be let go", func() bool { _, u := f.counts(); return u == 1 })
	if p := posts(); len(p) != 1 {
		t.Fatalf("posts: %v, want one", p)
	}
}

// When whether another copy checks it can't be told (the database is
// down), the check runs here: the same result posted twice beats none.
func TestMergeCheckLockUnreadableChecks(t *testing.T) {
	t.Parallel()

	f := &fakeCheckLock{}
	f.set(false, errors.New("database down"))
	app, posts := checkLockSite(t, f)
	app.queueCheck("acme/app", 42)
	waitUntil(t, "the check to be posted", func() bool { return len(posts()) > 0 })
}

// spinLimit is how many turns waitUntil gives the other goroutines before
// it gives up: far more than a busy -race runner needs.
const spinLimit = 1 << 26
