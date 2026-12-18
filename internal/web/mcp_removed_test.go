package web

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/mcp"
	"github.com/mergepace/mergepace/internal/oauth"
)

// claimsDB is fakeLaunchers that also says which accounts took a claim
// (AccountClaimer), as store.DB does from the saved event log.
type claimsDB struct {
	*fakeLaunchers
	claimed map[int64]bool // account ID → took a claim in acme/app
	err     error          // the database can't be read
	asked   atomic.Int32
}

func (d *claimsDB) AccountClaimed(_ context.Context, repo string, id int64) (bool, error) {
	d.asked.Add(1)
	if d.err != nil {
		return false, d.err
	}
	return strings.EqualFold(repo, "acme/app") && d.claimed[id], nil
}

// After a restart memory no longer knows the repository an account used
// through the connector; a claim it took, recent or saved, still tells it
// Mergepace was removed (#1382). Without a database, or if it can't be
// read, the answer stays the plain "can't see" one.
func TestRemovedNeedFindsSavedClaim(t *testing.T) {
	t.Parallel()

	octo := context.WithValue(context.Background(), mcpUserKey{}, &oauth.User{Login: "octo", ID: 1})
	ana := context.WithValue(context.Background(), mcpUserKey{}, &oauth.User{Login: "ana", ID: 2})
	removed := func(t *testing.T) *Server {
		t.Helper()
		app, _ := tokenServer(t)
		var installed atomic.Bool
		app.App = removedAppHost(t, &installed)
		app.markRemoved("acme/app")
		return app
	}
	isRemoved := func(err error) bool {
		var ue *mcp.UserError
		if !errors.As(err, &ue) {
			t.Fatalf("not a refusal: %v", err)
		}
		return ue.Msg == removedText
	}

	t.Run("no database", func(t *testing.T) {
		app := removed(t)
		if isRemoved(app.need(octo, "acme/app", true)) {
			t.Fatal("told removed with nothing remembered")
		}
	})
	t.Run("database with a claim", func(t *testing.T) {
		app := removed(t)
		db := &claimsDB{fakeLaunchers: &fakeLaunchers{saved: map[string]launcher.Launcher{}}, claimed: map[int64]bool{1: true}}
		app.Launch.Store = db
		if !isRemoved(app.need(octo, "acme/app", true)) {
			t.Fatal("saved claim not found")
		}
		if isRemoved(app.need(ana, "acme/app", true)) {
			t.Fatal("another account told removed")
		}
		if db.asked.Load() != 2 {
			t.Fatalf("database asked %d times, want 2", db.asked.Load())
		}
	})
	t.Run("database without one", func(t *testing.T) {
		app := removed(t)
		app.Launch.Store = &claimsDB{fakeLaunchers: &fakeLaunchers{saved: map[string]launcher.Launcher{}}}
		if isRemoved(app.need(octo, "acme/app", true)) {
			t.Fatal("told removed without a claim")
		}
	})
	t.Run("database unreadable", func(t *testing.T) {
		app := removed(t)
		app.Launch.Store = &claimsDB{fakeLaunchers: &fakeLaunchers{saved: map[string]launcher.Launcher{}}, claimed: map[int64]bool{1: true}, err: errors.New("down")}
		if isRemoved(app.need(octo, "acme/app", true)) {
			t.Fatal("told removed when the database can't be read")
		}
	})
	t.Run("recent claim in memory", func(t *testing.T) {
		app := removed(t)
		db := &claimsDB{fakeLaunchers: &fakeLaunchers{saved: map[string]launcher.Launcher{}}}
		app.Launch.Store = db
		app.Events.Add(events.Event{Repo: "acme/app", Kind: events.ClaimGranted, Agent: "octo/b1", Task: "#5", MakerID: 1, Maker: "octo"})
		if !isRemoved(app.need(octo, "acme/app", true)) {
			t.Fatal("recent claim not found")
		}
		if db.asked.Load() != 0 {
			t.Fatal("database asked though memory knew")
		}
		if isRemoved(app.need(ana, "acme/app", true)) {
			t.Fatal("another account told removed")
		}
	})
}

// lockedLog is a log destination tests can read while the server writes.
type lockedLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *lockedLog) count(s string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Count(l.buf.String(), s)
}

// The saved event log's "no" is kept for permTTL, next to the permission
// answers, so each connector call about a removed repository from an
// account that never claimed there doesn't read the database (#1392). A
// "yes" or an unreadable database isn't kept.
func TestUsedRemovedKeepsNo(t *testing.T) {
	t.Parallel()

	app, _ := tokenServer(t)
	now := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { return now }
	app.markRemoved("acme/app")
	db := &claimsDB{fakeLaunchers: &fakeLaunchers{saved: map[string]launcher.Launcher{}}, claimed: map[int64]bool{1: true}}
	app.Launch.Store = db
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		if app.usedRemoved(ctx, 2, "acme/app") {
			t.Fatal("account 2 never claimed")
		}
	}
	if n := db.asked.Load(); n != 1 {
		t.Fatalf("database asked %d times for a kept no, want 1", n)
	}
	if !app.usedRemoved(ctx, 1, "ACME/app") {
		t.Fatal("account 1 claimed there")
	}
	if !app.usedRemoved(ctx, 1, "acme/app") || db.asked.Load() != 3 {
		t.Fatalf("a yes is kept: database asked %d times, want 3", db.asked.Load())
	}
	if app.usedRemoved(ctx, 2, "ACME/APP") || db.asked.Load() != 3 {
		t.Fatalf("kept no not found whatever the case: database asked %d times", db.asked.Load())
	}

	now = now.Add(permTTL)
	if app.usedRemoved(ctx, 2, "acme/app") || db.asked.Load() != 4 {
		t.Fatalf("no kept past permTTL: database asked %d times, want 4", db.asked.Load())
	}

	db.claimed[2] = false
	db.err = errors.New("down")
	now = now.Add(permTTL)
	app.usedRemoved(ctx, 2, "acme/app")
	app.usedRemoved(ctx, 2, "acme/app")
	if db.asked.Load() != 6 {
		t.Fatalf("an unreadable database's answer was kept: asked %d times, want 6", db.asked.Load())
	}
}

// While the database is down, the "reading saved claims" warning is
// logged at most once per claimsReadWarnEvery, not on every refusal.
func TestUsedRemovedWarnsOncePerMinute(t *testing.T) {
	app, _ := tokenServer(t)
	logs := &lockedLog{}
	app.Log = slog.New(slog.NewTextHandler(logs, nil))
	now := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { return now }
	app.markRemoved("acme/app")
	app.Launch.Store = &claimsDB{fakeLaunchers: &fakeLaunchers{saved: map[string]launcher.Launcher{}}, err: errors.New("down")}
	ctx := context.Background()
	const line = "reading saved claims"

	for i := 0; i < 5; i++ {
		app.usedRemoved(ctx, int64(i+1), "acme/app")
	}
	if n := logs.count(line); n != 1 {
		t.Fatalf("warned %d times in a burst, want 1", n)
	}
	now = now.Add(claimsReadWarnEvery - time.Second)
	app.usedRemoved(ctx, 1, "acme/app")
	if n := logs.count(line); n != 1 {
		t.Fatalf("warned %d times within a minute, want 1", n)
	}
	now = now.Add(time.Second)
	app.usedRemoved(ctx, 1, "acme/app")
	if n := logs.count(line); n != 2 {
		t.Fatalf("warned %d times after a minute, want 2", n)
	}
}

// A claim kept in memory wins over a kept "no" (#1430): an account that
// claims in the repository after the saved event log said it never did is
// told it was removed at once, not after permTTL. The kept "no" lives
// apart from the permission answers, so emptying those keeps it.
func TestUsedRemovedClaimSinceKeptNo(t *testing.T) {
	t.Parallel()

	app, _ := tokenServer(t)
	now := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { return now }
	app.markRemoved("acme/app")
	db := &claimsDB{fakeLaunchers: &fakeLaunchers{saved: map[string]launcher.Launcher{}}, claimed: map[int64]bool{}}
	app.Launch.Store = db
	ctx := context.Background()
	if app.usedRemoved(ctx, 2, "acme/app") {
		t.Fatal("account 2 never claimed")
	}
	app.permMu.Lock()
	app.perms = nil // the permission answers emptied whole
	app.permMu.Unlock()
	if app.usedRemoved(ctx, 2, "acme/app") || db.asked.Load() != 1 {
		t.Fatalf("the kept no went with the permission answers: database asked %d times, want 1", db.asked.Load())
	}
	app.Events.Add(events.Event{At: now, Repo: "acme/app", Kind: events.ClaimGranted, Agent: "octo/builder", Task: "#5", MakerID: 2})
	if !app.usedRemoved(ctx, 2, "acme/app") {
		t.Fatal("a claim since the kept no doesn't count")
	}
}

// The kept "no" answers stay bounded: old ones go first, all of them when
// none is old.
func TestNotClaimedBounded(t *testing.T) {
	t.Parallel()

	app, _ := tokenServer(t)
	now := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	app.keepNotClaimed("old", now.Add(-permTTL))
	for i := range notClaimedMax - 1 {
		app.keepNotClaimed(fmt.Sprint(i), now)
	}
	app.keepNotClaimed("new", now)
	if _, ok := app.notClaimed["old"]; ok || len(app.notClaimed) != notClaimedMax {
		t.Fatalf("%d kept, old kept %v; want the old one gone and %d kept", len(app.notClaimed), ok, notClaimedMax)
	}
	app.keepNotClaimed("one more", now)
	if len(app.notClaimed) > notClaimedMax {
		t.Fatalf("%d kept, want at most %d", len(app.notClaimed), notClaimedMax)
	}
}
