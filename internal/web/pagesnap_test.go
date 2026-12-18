package web

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/github"
)

// snapCopy is one server copy with a test page whose reads wait for
// release and count in reads: the git host as a fake that blocks reads.
type snapCopy struct {
	app     *Server
	page    *snapPage[string]
	reads   atomic.Int64
	release chan struct{}
}

func newSnapCopy(t *testing.T, name string, st PageSnapStore, now *time.Time) *snapCopy {
	t.Helper()
	app, err := New(&github.Client{BaseURL: "http://127.0.0.1:1"}, config.Default(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	app.Now = func() time.Time { return *now }
	c := &snapCopy{app: app, release: make(chan struct{})}
	cache := &snapCache[string]{Store: st}
	c.page = &snapPage[string]{
		page: name, job: "test-" + name,
		fresh: 5 * time.Minute, maxAge: 10 * time.Minute, timeout: time.Minute, coalesce: 10 * time.Second,
		cache: func(*Server) *snapCache[string] { return cache },
		read: func(_ *Server, ctx context.Context, repo string) (string, bool) {
			c.reads.Add(1)
			select {
			case <-c.release:
			case <-ctx.Done():
			}
			return name + " read", false
		},
		keep:   func(d string) bool { return d != "failed" },
		encode: func(d string) ([]byte, error) { return []byte(d), nil },
		decode: func(b []byte) (string, error) {
			if string(b) == "garbage" {
				return "", errors.New("another shape")
			}
			return string(b), nil
		},
	}
	t.Cleanup(func() {
		select {
		case <-c.release:
		default:
			close(c.release)
		}
		cache.WG.Wait()
	})
	return c
}

// started is how many reads the copy's page started.
func (c *snapCopy) started() int {
	cache := c.page.cache(c.app)
	cache.Mu.Lock()
	defer cache.Mu.Unlock()
	return cache.Reads
}

// A new server copy with saved data answers from it at once: fresh data
// starts no read of the git host, and old data goes out with "Updated …
// · updating" while one read runs behind it.
func TestPageSnapNewCopyAnswersFromSaved(t *testing.T) {
	t.Parallel()
	st := &MemoryPageSnaps{}
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	if err := st.SavePageSnap(context.Background(), "acme/app", "home", []byte("saved"), now.Add(-3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	c := newSnapCopy(t, "home", st, &now)
	res, ok := c.page.entryFor(c.app, nil, "Acme/App")
	if !ok || res.d != "saved" || !res.saved || res.updating {
		t.Fatalf("got %+v %v, want the saved data, no read", res, ok)
	}
	if got := savedUpdated(res); got != "Updated 3 minutes ago" {
		t.Errorf("line %q", got)
	}
	if n := c.started(); n != 0 {
		t.Fatalf("%d reads behind fresh saved data, want none", n)
	}

	// Older than fresh: still answered at once, one read behind it.
	now = now.Add(10 * time.Minute)
	for range 3 {
		res, ok = c.page.entryFor(c.app, nil, "acme/app")
		if !ok || res.d != "saved" || !res.updating {
			t.Fatalf("got %+v %v, want the saved data, updating", res, ok)
		}
	}
	if got := savedUpdated(res); got != "Updated 13 minutes ago · updating" {
		t.Errorf("line %q", got)
	}
	close(c.release)
	c.page.cache(c.app).WG.Wait()
	if n := c.reads.Load(); n != 1 {
		t.Fatalf("%d reads, want 1", n)
	}
	res, _ = c.page.entryFor(c.app, nil, "acme/app")
	if res.d != "home read" || res.saved {
		t.Fatalf("got %+v, want this copy's read", res)
	}
	// The read is saved for the next copy, under its own page.
	data, at, found, _ := st.PageSnap(context.Background(), "acme/app", "home")
	if !found || string(data) != "home read" || !at.Equal(now) {
		t.Fatalf("saved %q at %s %v", data, at, found)
	}
	if _, _, found, _ := st.PageSnap(context.Background(), "acme/app", "today"); found {
		t.Fatal("saved under another page")
	}
}

// Memory keeps at most snapMaxRepos repositories per page, the least
// recently asked for going first.
func TestPageSnapMemoryBounded(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	c := newSnapCopy(t, "home", nil, &now)
	close(c.release)
	cache := c.page.cache(c.app)
	for i := range snapMaxRepos + 5 {
		now = now.Add(time.Second)
		c.page.peekFor(c.app, nil, "acme/r"+strconv.Itoa(i))
		cache.WG.Wait()
	}
	cache.Mu.Lock()
	defer cache.Mu.Unlock()
	if n := len(cache.M); n > snapMaxRepos {
		t.Fatalf("%d repositories kept, want at most %d", n, snapMaxRepos)
	}
	if _, ok := cache.M["acme/r0"]; ok {
		t.Fatal("the least recently asked for was kept")
	}
	if _, ok := cache.M["acme/r"+strconv.Itoa(snapMaxRepos+4)]; !ok {
		t.Fatal("the latest was dropped")
	}
}
