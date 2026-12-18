package web

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/integration"
	"github.com/mergepace/mergepace/internal/route"
)

// "Is GitHub answering?" is read from one place, the client's Health: the
// repository page's banner and the merge check's wait both follow it, with
// the same words as before. An outage then a recovery is one change each
// way, on a fake clock.
func TestHostHealthOneAnswer(t *testing.T) {
	t.Parallel()

	var now atomic.Int64
	start := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	now.Store(start.UnixNano())
	clock := func() time.Time { return time.Unix(0, now.Load()).UTC() }
	h := &integration.Health{}
	src := &stallRepoSource{started: make(chan struct{}, 10)} // answers at once, no error
	s := &Server{Now: clock, GitHub: &github.Client{Health: h, Now: clock}, Router: &route.Router{Src: src}}
	banner := func() string {
		t.Helper()
		s.hostNotice(context.Background(), "acme/app") // starts the page's own read
		s.waitBackground()
		_, b, _ := s.hostNotice(context.Background(), "acme/app")
		return b
	}

	if b := banner(); b != "" {
		t.Fatalf("all well: banner %q", b)
	}
	if s.hostWait() != 0 || s.backoff(1) != 30*time.Second {
		t.Fatalf("all well: wait %v, backoff %v", s.hostWait(), s.backoff(1))
	}

	// Calls to GitHub fail (a merge check's, say): the page says so with
	// its usual words, and the merge check waits out GitHub's backoff.
	h.Record("github", "api.github.com", clock(), time.Second, "answered 503")
	h.Record("github", "api.github.com", clock(), time.Second, "answered 503")
	now.Add(int64(hostRecheck))
	if b := banner(); b == "" || b[:len("GitHub isn't answering.")] != "GitHub isn't answering." {
		t.Fatalf("outage: banner %q", b)
	}
	wait := s.hostWait()
	if wait <= 0 {
		t.Fatal("no wait during the outage")
	}
	if got := s.runCheck(context.Background(), "acme/app", 1, 0); got < wait/2 {
		t.Fatalf("runCheck tried during the outage: waits %v, want about %v", got, wait)
	}

	// An answer again: the banner goes and the waits end.
	now.Add(int64(integration.LongestBackoff))
	h.Record("github", "api.github.com", clock(), time.Second, "")
	now.Add(int64(hostRecheck))
	if b := banner(); b != "" {
		t.Fatalf("recovered: banner %q", b)
	}
	if s.hostWait() != 0 || s.backoff(1) != 30*time.Second {
		t.Fatalf("recovered: wait %v, backoff %v", s.hostWait(), s.backoff(1))
	}
}
