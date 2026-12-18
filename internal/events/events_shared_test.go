package events

import (
	"context"
	"runtime"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// fakeShared is a Backend holding what other server copies wrote.
type fakeShared struct {
	recent, longer []Event // newest first
	fail           error
	reads          atomic.Int32
	hold           chan struct{} // when set, each read waits for it
}

func (f *fakeShared) Recent(_ context.Context, repo string, n int, _ time.Time) ([]Event, error) {
	f.reads.Add(1)
	if f.hold != nil {
		<-f.hold
	}
	if f.fail != nil {
		return nil, f.fail
	}
	return f.recent[:min(n, len(f.recent))], nil
}

func (f *fakeShared) KeptLonger(_ context.Context, repo string, _ time.Time) ([]Event, error) {
	f.reads.Add(1)
	if f.hold != nil {
		<-f.hold
	}
	if f.fail != nil {
		return nil, f.fail
	}
	return f.longer, nil
}

// settle waits until no read of the shared events runs. Call it inside a
// synctest bubble: it returns once every goroutine there is blocked.
func settle(t *testing.T, l *Log) {
	t.Helper()
	synctest.Wait()
	l.mu.Lock()
	n := l.reading
	l.mu.Unlock()
	if n != 0 {
		t.Fatal("reads of the shared events still running")
	}
}

// #919: with a database, Recent and KeptLonger give every copy's events
// with this copy's own, each once; reads are reused for SharedFresh; a
// failing database gives this copy's own.
func TestSharedEvents(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now().UTC().Truncate(time.Microsecond)
		var l Log
		mine := Event{Repo: "acme/app", Kind: ClaimGranted, Agent: "octo/a", At: now.Add(-time.Minute)}
		l.Add(mine)
		other := Event{Repo: "acme/app", Kind: ClaimGranted, Agent: "octo/b", At: now.Add(-30 * time.Second)}
		hand := Event{Repo: "acme/app", Kind: ReviewHandedOut, PR: 7, Detail: "abc -", At: now.Add(-10 * time.Second)}
		f := &fakeShared{recent: []Event{hand, other, mine}, longer: []Event{hand}}
		l.UseBackend(f)
		// Recent never waits: before the first read, this copy's own.
		if got := l.Recent("acme/app", 10); len(got) != 1 || got[0] != mine {
			t.Fatalf("recent before the first read: %+v", got)
		}
		// SharedKnown waits (briefly, sharedWait) for both reads.
		if !l.SharedKnown("acme/app") {
			t.Fatal("first reads: unknown")
		}
		got := l.Recent("acme/app", 10)
		if len(got) != 3 || got[0] != hand || got[1] != other || got[2] != mine {
			t.Fatalf("recent: %+v", got)
		}
		if kl := l.KeptLonger("Acme/App"); len(kl) != 1 || kl[0] != hand {
			t.Fatalf("kept longer: %+v", kl)
		}
		l.Recent("acme/app", 10)
		settle(t, &l)
		if n := f.reads.Load(); n != 2 {
			t.Fatalf("%d reads, want 2 (one per sort, then reused)", n)
		}
		// An own event recorded after the read shows at once.
		l.Add(Event{Repo: "acme/app", Kind: ReviewHandedOut, PR: 8, Detail: "def -"})
		if kl := l.KeptLonger("acme/app"); len(kl) != 2 || kl[0].PR != 8 {
			t.Fatalf("own hand-out after the read: %+v", kl)
		}
		if got := l.Recent("acme/app", 2); len(got) != 2 || got[0].PR != 8 {
			t.Fatalf("limit: %+v", got)
		}

		// A failing database: this copy's own, and no read again until
		// sharedRetry has passed.
		var down Log
		down.Add(mine)
		fd := &fakeShared{fail: context.DeadlineExceeded}
		down.UseBackend(fd)
		for range 3 {
			if got := down.Recent("acme/app", 10); len(got) != 1 || got[0] != mine {
				t.Fatalf("database down: %+v", got)
			}
			settle(t, &down)
		}
		if n := fd.reads.Load(); n != 1 {
			t.Fatalf("%d reads of a failing database, want 1 until sharedRetry", n)
		}
		if down.SharedKnown("acme/app") {
			t.Fatal("database down: what other copies recorded counts as known")
		}
		var alone Log
		if !alone.SharedKnown("acme/app") {
			t.Fatal("no database: unknown")
		}
	})
}

// #919: a read older than sharedMaxAge doesn't count. After a quiet spell,
// SharedKnown reads again (waiting briefly), so the calls after it see
// what another copy recorded meanwhile, such as a hand-out.
func TestSharedEventsIdleThenRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var l Log
		f := &fakeShared{}
		l.UseBackend(f)
		if got := l.KeptLonger("acme/app"); len(got) != 0 {
			t.Fatalf("kept longer before: %+v", got)
		}
		if got := l.Recent("acme/app", 10); len(got) != 0 {
			t.Fatalf("recent before: %+v", got)
		}
		settle(t, &l)
		if !l.SharedKnown("acme/app") {
			t.Fatal("fresh reads: unknown")
		}
		// Idle: the reads grow old.
		l.mu.Lock()
		for _, r := range l.shared {
			r.at = r.at.Add(-3 * SharedFresh)
		}
		l.mu.Unlock()
		hand := Event{Repo: "acme/app", Kind: ReviewHandedOut, PR: 7, Detail: "abc -", At: time.Now().UTC().Truncate(time.Microsecond)}
		f.recent, f.longer = []Event{hand}, []Event{hand}
		if !l.SharedKnown("acme/app") {
			t.Fatal("after a quiet spell: unknown")
		}
		if got := l.KeptLonger("acme/app"); len(got) != 1 || got[0] != hand {
			t.Fatalf("kept longer after a quiet spell: %+v", got)
		}
		if got := l.Recent("acme/app", 10); len(got) != 1 || got[0] != hand {
			t.Fatalf("recent after a quiet spell: %+v", got)
		}
		settle(t, &l)
		// Old reads and a database that fails now: unknown, not the old view.
		l.mu.Lock()
		for _, r := range l.shared {
			r.at = r.at.Add(-3 * SharedFresh)
		}
		l.mu.Unlock()
		f.fail = context.DeadlineExceeded
		if l.SharedKnown("acme/app") {
			t.Fatal("old reads and a failing database: known")
		}
		settle(t, &l)
	})
}

// #919: Recent and KeptLonger never wait for the database (they run under
// server-wide locks). SharedKnown waits at most sharedWait for both sorts
// together, and only the first caller: once one waited for a read in vain,
// others don't wait for it. Only one read per repository and sort runs at
// a time.
func TestSharedEventsWaitBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var l Log
		mine := Event{Repo: "acme/app", Kind: ClaimGranted, Agent: "octo/a", At: time.Now()}
		l.Add(mine)
		f := &fakeShared{hold: make(chan struct{})}
		l.UseBackend(f)
		start := time.Now()
		for range 5 {
			if got := l.Recent("acme/app", 10); len(got) != 1 || got[0].Agent != mine.Agent {
				t.Fatalf("recent with the database hanging: %+v", got)
			}
			l.KeptLonger("acme/app")
		}
		if d := time.Since(start); d >= sharedWait/2 {
			t.Fatalf("Recent and KeptLonger took %v with the database hanging, want no wait", d)
		}
		start = time.Now()
		if l.SharedKnown("acme/app") {
			t.Fatal("database hanging: known")
		}
		if d := time.Since(start); d < sharedWait || d >= sharedWait+sharedWait/2 {
			t.Fatalf("SharedKnown waited %v, want sharedWait for both sorts together", d)
		}
		start = time.Now()
		if l.SharedKnown("acme/app") {
			t.Fatal("database hanging, asked again: known")
		}
		if d := time.Since(start); d >= sharedWait/2 {
			t.Fatalf("SharedKnown waited %v again for a read already waited for in vain", d)
		}
		if n := f.reads.Load(); n > 2 {
			t.Fatalf("%d reads at once, want at most one per sort", n)
		}
		close(f.hold)
		settle(t, &l)
	})
}

// #2327: WaitWritten wakes as soon as the events up to its mark are
// written or dropped, not on a timer, and stops when ctx ends.
func TestWaitWrittenWakes(t *testing.T) {
	t.Parallel()
	var l Log
	l.UseBackend(&fakeShared{})
	l.Add(Event{Repo: "acme/app", Kind: PausedEverything, Agent: "octo"})
	mark := l.RenameAgent([]string{PausedEverything}, "octo", "a deleted account")

	waiting := func() chan bool {
		done := make(chan bool, 1)
		go func() { done <- l.WaitWritten(context.Background(), mark) }()
		for { // until it waits on the channel
			l.mu.Lock()
			w := l.written != nil
			l.mu.Unlock()
			if w {
				return done
			}
			runtime.Gosched()
		}
	}
	done := waiting()
	l.mu.Lock()
	wake := l.written
	l.mu.Unlock()
	l.Add(Event{Repo: "acme/app", Kind: ClaimGranted, Agent: "hubot"}) // newer: no wake-up needed
	l.mu.Lock()
	same := l.written == wake
	l.mu.Unlock()
	select {
	case <-wake:
		t.Fatal("a newer event woke WaitWritten's waiters")
	default:
	}
	if !same {
		t.Fatal("a newer event replaced WaitWritten's channel")
	}
	select {
	case <-done:
		t.Fatal("WaitWritten done before anything was written")
	default:
	}
	l.Written(mark)
	if !<-done {
		t.Error("WaitWritten: not done after Written")
	}

	// Dropped unsaved (too many pending) counts as done too.
	l.Add(Event{Repo: "acme/app", Kind: PausedEverything, Agent: "octo"})
	_, mark = l.Pending()
	done = waiting()
	for i := 0; i <= keepPending; i++ {
		l.Add(Event{Repo: "acme/app", Kind: ClaimGranted, Agent: "hubot"})
	}
	if !<-done {
		t.Error("WaitWritten: not done after its events were dropped")
	}

	ctx, cancel := context.WithCancel(context.Background())
	_, mark = l.Pending()
	cancel()
	if l.WaitWritten(ctx, mark) {
		t.Error("WaitWritten: done with ctx ended and events pending")
	}
}

// #2356: swapping the backend wakes WaitWritten's waiters, so they look
// again: with no database left, nothing is waited for.
func TestUseBackendWakesWaitWritten(t *testing.T) {
	t.Parallel()
	var l Log
	l.UseBackend(&fakeShared{})
	l.Add(Event{Repo: "acme/app", Kind: PausedEverything, Agent: "octo"})
	_, mark := l.Pending()
	done := make(chan bool, 1)
	go func() { done <- l.WaitWritten(context.Background(), mark) }()
	for { // until it waits on the channel
		l.mu.Lock()
		w := l.written != nil
		l.mu.Unlock()
		if w {
			break
		}
		runtime.Gosched()
	}
	l.UseBackend(nil)
	select {
	case ok := <-done:
		if !ok {
			t.Error("WaitWritten: not done once the database was gone")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("WaitWritten still waiting after the backend changed")
	}
}
