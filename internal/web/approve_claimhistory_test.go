package web

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// warnCounter is a msgCounter (lines starting with its prefix) that also
// counts those lines per repository.
type warnCounter struct {
	msgCounter
	n map[string]int
}

func (c *warnCounter) WithAttrs([]slog.Attr) slog.Handler { return c }
func (c *warnCounter) WithGroup(string) slog.Handler      { return c }
func (c *warnCounter) Handle(ctx context.Context, r slog.Record) error {
	if !strings.HasPrefix(r.Message, c.prefix) {
		return nil
	}
	_ = c.msgCounter.Handle(ctx, r)
	r.Attrs(func(a slog.Attr) bool {
		if a.Key == "repo" {
			c.mu.Lock()
			if c.n == nil {
				c.n = map[string]int{}
			}
			c.n[a.Value.String()]++
			c.mu.Unlock()
		}
		return true
	})
	return nil
}

func (c *warnCounter) count(repo string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n[repo]
}

// claimHistoryWarnings counts the "claim history unavailable" lines.
func claimHistoryWarnings() *warnCounter {
	return &warnCounter{msgCounter: msgCounter{prefix: "claim history unavailable"}}
}

// A database outage logs "claim history unavailable" at most once a minute
// per repository, and every call still gets the same error.
func TestClaimHistoryWarningOncePerMinute(t *testing.T) {
	_, app, _ := mergeSite(t)
	logs := claimHistoryWarnings()
	app.Log = slog.New(logs)
	var mu sync.Mutex
	now := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	advance := func(d time.Duration) { mu.Lock(); now = now.Add(d); mu.Unlock() }
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, errors.New("db down") }
	check := func(repo string) {
		t.Helper()
		claimed, err := app.claimedIn(context.Background(), repo, "reviewer")
		if claimed || err != errNoHistory {
			t.Fatalf("%s: got %v %v, want errNoHistory every time", repo, claimed, err)
		}
	}

	check("acme/app")
	check("acme/app")
	advance(59 * time.Second)
	check("ACME/App") // same repository, other case
	if n := logs.count("acme/app"); n != 1 {
		t.Fatalf("logged %d times in the same minute, want 1", n)
	}
	// Another repository gets its own first warning at once.
	check("acme/other")
	if n := logs.count("acme/other"); n != 1 {
		t.Fatalf("second repository logged %d times, want 1", n)
	}
	// After a minute, the first one logs again.
	advance(time.Second)
	check("acme/app")
	if n := logs.count("acme/app"); n != 2 {
		t.Fatalf("logged %d times after a minute, want 2", n)
	}
	check("acme/app")
	if n := logs.count("acme/app"); n != 2 {
		t.Fatalf("logged %d times, want still 2", n)
	}
}

// Many repositories at once never grow the limiter past its cap, and calls
// from many goroutines are safe.
func TestClaimHistoryWarningsStayBounded(t *testing.T) {
	_, app, _ := mergeSite(t)
	logs := claimHistoryWarnings()
	app.Log = slog.New(logs)
	now := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { return now } // all in the same minute
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, errors.New("db down") }
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < maxHistoryWarnings/2+50; i++ {
				repo := "acme/r" + strconv.Itoa(g) + "-" + strconv.Itoa(i)
				if _, err := app.claimedIn(context.Background(), repo, "reviewer"); err != errNoHistory {
					t.Errorf("%s: err %v, want errNoHistory", repo, err)
				}
			}
		}(g)
	}
	wg.Wait()
	if n := app.approveLimits().history.size(); n > maxHistoryWarnings {
		t.Fatalf("remembers %d repositories, want at most %d", n, maxHistoryWarnings)
	}
	// Each repository still got its first warning.
	if n := logs.count("acme/r3-0"); n != 1 {
		t.Fatalf("a new repository logged %d times, want 1", n)
	}
	// Entries older than a minute make room before the oldest is dropped.
	l := &warnLimiter{every: time.Minute, max: 2}
	t0 := now
	l.allow("a/1", t0)
	l.allow("a/2", t0.Add(10*time.Second))
	if !l.allow("a/3", t0.Add(65*time.Second)) || l.size() != 2 {
		t.Fatalf("size %d, want 2 after forgetting a/1", l.size())
	}
	if l.allow("a/2", t0.Add(66*time.Second)) {
		t.Fatal("a/2 was forgotten instead of the expired a/1")
	}
	// Full and nothing expired: the one logged longest ago is dropped.
	l = &warnLimiter{every: time.Minute, max: 2}
	l.allow("a/1", t0)
	l.allow("a/2", t0.Add(time.Second))
	l.allow("a/3", t0.Add(2*time.Second))
	if l.size() != 2 || l.allow("a/3", t0.Add(3*time.Second)) {
		t.Fatalf("size %d; a/3 should still be remembered", l.size())
	}
}
