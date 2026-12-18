package web

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/launcher"
)

// lockedWriter writes to w under mu.
type lockedWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (l lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// #2067: a start that can't be read counts as unknown (every base change
// refuses), logged at most once a minute per repository. Approving under
// its name is refused before the base is read (startNameRefusal, #2146):
// try again.
func TestUnreadableStartRefusesAndLogsOnce(t *testing.T) {
	t.Parallel()

	_, app, h := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	var logs bytes.Buffer
	var mu sync.Mutex
	app.Log = slog.New(slog.NewTextHandler(lockedWriter{&mu, &logs}, nil))
	changed := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	now := changed.Add(time.Hour)
	app.Now = func() time.Time { return now }
	db := newStartsDB(launcher.Start{ID: "s-00000000a1", Repo: "acme/app", LauncherID: "l-1", Role: launcher.RoleReviewer, PR: 42, Head: "abc123",
		At: changed.Add(-time.Hour), Result: launcher.ResultSent, MCPLogin: "rev", MCPID: 7})
	db.setDown()
	app.Launch.Store = db
	h.mu.Lock()
	h.timeline = `[{"event":"base_ref_changed","created_at":"` + changed.Format(time.RFC3339) + `"}]`
	h.mu.Unlock()
	if _, err := app.approve(connectorCtx("rev", 7), "acme/app", 42, "rev-s-00000000a1", "abc123"); err == nil || !strings.Contains(err.Error(), "Try again in a minute") {
		t.Fatalf("approval with the start unreadable: %v, want refused, try again", err)
	}
	for range 2 {
		if got := app.reviewedSince(context.Background(), "acme/app", 42, "abc123", "rev-s-00000000a1", binding{maker: 7, connector: true, login: "rev"}, nil); !got.IsZero() {
			t.Fatalf("reviewed since %v with the start unreadable, want unknown", got)
		}
	}
	mu.Lock()
	out := logs.String()
	mu.Unlock()
	// The refusal (#2205, item 5) and reviewedSince share one limit: one
	// warning a minute, whichever comes first.
	if n := strings.Count(out, "couldn't read the start an approval"); n != 1 || !strings.Contains(out, "start=s-00000000a1") {
		t.Fatalf("logged %d times, want once with the start ID: %q", n, out)
	}
}

// #2067: while no earlier base-change refusal can be read, a refused run
// asking again is recorded at most once per baseRefusedAgain for the same
// agent, head and base; another agent, or the next window, records again.
func TestBaseChangeRefusedFreshOncePerWindow(t *testing.T) {
	t.Parallel()

	_, app, _ := mergeSite(t)
	now := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { return now }
	last := now.Add(-time.Minute)
	b := binding{maker: 7, connector: true}
	count := func() int {
		n := 0
		for _, e := range app.Events.KeptLonger("acme/app") {
			if e.Kind == events.ApproveRefused && strings.HasPrefix(e.Detail, baseRefusedPrefix) {
				n++
			}
		}
		return n
	}
	for range 5 {
		app.recordBaseChangeRefused("acme/app", 42, "abc123", "main", "rev/r1", b, last, true)
		now = now.Add(10 * time.Second)
	}
	if n := count(); n != 1 {
		t.Fatalf("recorded %d times in a few seconds, want 1", n)
	}
	app.recordBaseChangeRefused("acme/app", 42, "abc123", "main", "rev/r2", b, last, true)
	if n := count(); n != 2 {
		t.Fatalf("another agent: %d recorded, want 2", n)
	}
	now = now.Add(baseRefusedAgain)
	app.recordBaseChangeRefused("acme/app", 42, "abc123", "main", "rev/r1", b, last, true)
	if n := count(); n != 3 {
		t.Fatalf("after the window: %d recorded, want 3", n)
	}
}

// #2115: a connector session can't approve under a name ending with the
// ID of a start made for another account's run; its own start's ID, a
// start ID no start has and a name without one are fine. A start that
// can't be read refuses (fail closed). Access keys: #2145's test.
func TestConnectorApproveUnderAnotherAccountsStart(t *testing.T) {
	t.Parallel()

	_, app, _ := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	now := time.Now()
	db := newStartsDB(
		launcher.Start{ID: "s-00000000a1", Repo: "acme/app", LauncherID: "l-1", Role: launcher.RoleReviewer, PR: 42, At: now, Result: launcher.ResultSent, MCPLogin: "rev", MCPID: 7},
		launcher.Start{ID: "s-00000000b1", Repo: "acme/app", LauncherID: "l-1", Role: launcher.RoleReviewer, PR: 42, At: now, Result: launcher.ResultSent, MCPLogin: "mallory", MCPID: 9})
	app.Launch.Store = db
	if _, err := app.approve(connectorCtx("mallory", 9), "acme/app", 42, "mallory/reviewer-s-00000000a1", "abc123"); err == nil || !strings.Contains(err.Error(), "another account's run") {
		t.Fatalf("another account's start ID: %v, want refused", err)
	}
	if n := len(app.Approvals.For("acme/app", 42, "abc123")); n != 0 {
		t.Fatalf("%d approvals stored, want none", n)
	}
	for _, name := range []string{"mallory/reviewer-s-00000000b1", "mallory/reviewer-s-00000000ff", "mallory/reviewer"} {
		if _, err := app.approve(connectorCtx("mallory", 9), "acme/app", 42, name, "abc123"); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	// A start whose launcher has no runs_as and whose run kept no account
	// (#2115's review): nobody's in particular, so its own run's name is
	// taken, as before.
	db.saved["l-solo"] = launcher.Launcher{ID: "l-solo", Repo: "acme/app", Roles: []launcher.Role{launcher.RoleReviewer}}
	db.starts = append(db.starts,
		launcher.Start{ID: "s-00000000c1", Repo: "acme/app", LauncherID: "l-solo", Role: launcher.RoleReviewer, PR: 42, At: now, Result: launcher.ResultSent},
		launcher.Start{ID: "s-00000000e1", Repo: "acme/app", LauncherID: "l-gone", Role: launcher.RoleReviewer, PR: 42, At: now, Result: launcher.ResultSent})
	if _, err := app.approve(connectorCtx("rev", 7), "acme/app", 42, "rev/reviewer-s-00000000c1", "abc123"); err != nil {
		t.Fatalf("own start with no owner: %v, want taken", err)
	}
	// Whose run it was can't be told (its launcher is gone): refused,
	// saying so, not "another account's run".
	if _, err := app.approve(connectorCtx("rev", 7), "acme/app", 42, "rev/reviewer-s-00000000e1", "abc123"); err == nil || !strings.Contains(err.Error(), "launcher was removed") {
		t.Fatalf("launcher gone: %v, want refused", err)
	}
	// The start's owner can't be read just now (its launcher can't be):
	// refused, try again.
	app.Launch.Store = launchersUnread{db}
	if _, err := app.approve(connectorCtx("rev", 7), "acme/app", 42, "rev/reviewer-s-00000000c1", "abc123"); err == nil || !strings.Contains(err.Error(), "Try again in a minute") {
		t.Fatalf("owner unreadable: %v, want refused", err)
	}
	// The start itself can't be read: refused, try again.
	app.Launch.Store = db
	db.setDown()
	if _, err := app.approve(connectorCtx("rev", 7), "acme/app", 42, "rev/reviewer-s-00000000a1", "abc123"); err == nil || !strings.Contains(err.Error(), "Try again in a minute") {
		t.Fatalf("start unreadable: %v, want refused", err)
	}
}

// launchersUnread is startsDB whose launchers can't be read, so a start's
// owner can't be.
type launchersUnread struct{ *startsDB }

func (launchersUnread) RepoLaunchers(context.Context, string) ([]launcher.Launcher, error) {
	return nil, errors.New("launchers unreadable")
}

// #2146: a refusal recorded, or already recorded under its once-key
// (which never expires, as after its note did), is noted, so a repeat
// reads no starts; one that can't be recorded at all isn't noted.
func TestRefusedNotedWhenRecordedOrAlready(t *testing.T) {
	t.Parallel()

	_, app, _ := mergeSite(t)
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { return now }
	key := approveRefusedKey("acme/app", "s-00000000a1", 42)
	// Already recorded under its once-key (e.g. by another path).
	app.Events.AddOnce(events.Event{Repo: "acme/app", Kind: events.ApproveRefused, PR: 42, Agent: "octo/reviewer-s-00000000a1", MakerID: 1},
		"approve_refused "+key, now.Add(-time.Hour))
	app.recordApproveRefused("acme/app", 42, "octo/reviewer-s-00000000a1", "s-00000000a1", 1, false)
	if !app.refusedNotes().seen("acme/app", key, now) {
		t.Fatal("not noted though it was already recorded")
	}
	// Recorded: noted.
	other := approveRefusedKey("acme/app", "s-00000000a2", 42)
	app.recordApproveRefused("acme/app", 42, "octo/reviewer-s-00000000a2", "s-00000000a2", 1, false)
	if !app.refusedNotes().seen("Acme/App", other, now) {
		t.Fatal("not noted after recording")
	}
	// Can't be recorded (no repository): not noted.
	app.recordApproveRefused("", 42, "octo/reviewer-s-00000000a3", "s-00000000a3", 1, false)
	if app.refusedNotes().seen("", approveRefusedKey("", "s-00000000a3", 42), now) {
		t.Fatal("noted though it can't be recorded")
	}
	// The note expired: the repeat refusal reads the starts once, finds it
	// already recorded and notes it again, so the next reads none.
	now = now.Add(2 * time.Hour)
	db := &countedStarts{startsDB: newStartsDB(launcher.Start{ID: "s-00000000a1", Repo: "acme/app", LauncherID: "l-1", Role: launcher.RoleReviewer, PR: 42, At: now.Add(-time.Minute), MCPID: 1})}
	app.Launch.Store = db
	asked := func() int { return int(db.reads.Load()) }
	app.approveRefusedByRun(context.Background(), "acme/app", 42, "octo/reviewer-s-00000000a1", 1)
	first := asked()
	if first == 0 || !app.refusedNotes().seen("acme/app", key, now) {
		t.Fatalf("the repeat wasn't noted (starts read %d times)", first)
	}
	app.approveRefusedByRun(context.Background(), "acme/app", 42, "octo/reviewer-s-00000000a1", 1)
	if asked() != first {
		t.Fatal("a noted repeat read the starts again")
	}
	// Notes are each server's own.
	_, app2, _ := mergeSite(t)
	if app2.refusedNotes().seen("acme/app", other, app2.Now()) || app2.refusedNotes() == app.refusedNotes() {
		t.Fatal("another server shares the notes")
	}
}

// countedStarts is startsDB counting its RecentStarts reads.
type countedStarts struct {
	*startsDB
	reads atomic.Int32
}

func (c *countedStarts) RecentStarts(ctx context.Context, repo string, since time.Time) ([]launcher.Start, error) {
	c.reads.Add(1)
	return c.startsDB.RecentStarts(ctx, repo, since)
}

// #2146: refusedNotes is capped per repository, so a busy repository
// doesn't push out another's notes; expired notes go first.
func TestRefusedNotesPerRepo(t *testing.T) {
	t.Parallel()

	n := &repoNotes{every: time.Hour, perRepo: 3, repos: 2}
	t0 := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	n.note("acme/quiet", "q", t0)
	for i := range 10 {
		n.note("acme/busy", fmt.Sprint("b", i), t0.Add(time.Duration(i)*time.Second))
	}
	if keys, repos := n.size("acme/busy"); keys != 3 || repos != 2 {
		t.Fatalf("busy: %d keys in %d repositories, want 3 in 2", keys, repos)
	}
	if !n.seen("acme/quiet", "q", t0.Add(time.Minute)) {
		t.Fatal("a busy repository pushed out another's note")
	}
	if !n.seen("acme/busy", "b9", t0.Add(time.Minute)) || n.seen("acme/busy", "b0", t0.Add(time.Minute)) {
		t.Fatal("the busy repository kept the wrong notes")
	}
	// Expired notes go before a newer one: b7 to b9 are over an hour old.
	n.note("acme/busy", "late", t0.Add(70*time.Minute))
	if keys, _ := n.size("acme/busy"); keys != 1 || !n.seen("acme/busy", "late", t0.Add(70*time.Minute)) {
		t.Fatalf("busy: %d keys, want only the new one", keys)
	}
	// A third repository: the one with nothing noted within the hour goes.
	n.note("acme/third", "t", t0.Add(70*time.Minute))
	if _, repos := n.size("acme/third"); repos != 2 || n.seen("acme/quiet", "q", t0.Add(70*time.Minute)) || !n.seen("acme/busy", "late", t0.Add(70*time.Minute)) {
		t.Fatalf("%d repositories; the expired one should have gone", repos)
	}
}

// #2205, item 5: when the start an agent name names can't be read,
// startNameRefusal refuses (try again) and logs it, at most once a minute
// per repository.
func TestStartNameRefusalLogsUnreadStart(t *testing.T) {
	t.Parallel()

	_, app, _ := mergeSite(t)
	var logs bytes.Buffer
	var mu sync.Mutex
	app.Log = slog.New(slog.NewTextHandler(lockedWriter{&mu, &logs}, nil))
	db := newStartsDB(launcher.Start{ID: "s-00000000a1", Repo: "acme/app", LauncherID: "l-1", Role: launcher.RoleReviewer, PR: 42, At: time.Now()})
	db.setDown()
	app.Launch.Store = db
	for range 3 {
		err := app.startNameRefusal(context.Background(), "acme/app", "reviewer-s-00000000a1", binding{maker: 7, connector: true, login: "rev"}, nil)
		if err == nil || !strings.Contains(err.Error(), "Try again in a minute") {
			t.Fatalf("start unreadable: %v, want refused, try again", err)
		}
	}
	mu.Lock()
	out := logs.String()
	mu.Unlock()
	if n := strings.Count(out, "couldn't read the start an approval's agent name names"); n != 1 || !strings.Contains(out, "start=s-00000000a1") {
		t.Fatalf("logged %d times, want once with the start: %s", n, out)
	}
}

// #2205, item 6: refusedNotes keeps its repositories in the order they
// were last noted in, so making room for another forgets the one noted in
// longest ago (and every one with nothing noted within the hour) without
// reading every key.
func TestRefusedNotesForgetsTheRepoNotedInLongestAgo(t *testing.T) {
	t.Parallel()

	n := &repoNotes{every: time.Hour, perRepo: 3, repos: 3}
	t0 := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	at := func(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }
	n.note("acme/r1", "a", at(0))
	n.note("acme/r2", "a", at(1))
	n.note("acme/r3", "a", at(2))
	n.note("ACME/r1", "b", at(3)) // r1 noted in again: r2 is now the oldest
	n.note("acme/r4", "a", at(4))
	if _, repos := n.size("acme/r4"); repos != 3 {
		t.Fatalf("%d repositories, want 3", repos)
	}
	if n.seen("acme/r2", "a", at(5)) || !n.seen("acme/r1", "a", at(5)) || !n.seen("acme/r3", "a", at(5)) || !n.seen("acme/r4", "a", at(5)) {
		t.Fatal("the wrong repository was forgotten: want only acme/r2")
	}
	// Over an hour on: r3 and r1 have nothing noted within the hour and
	// both go, though one would be enough room; r4 too, noted at 4s.
	late := t0.Add(2 * time.Hour)
	n.note("acme/r5", "a", late)
	if _, repos := n.size("acme/r5"); repos != 1 || !n.seen("acme/r5", "a", late) {
		t.Fatalf("%d repositories, want only the new one", repos)
	}
	// And the order still works after that.
	n.note("acme/r6", "a", late.Add(time.Second))
	n.note("acme/r7", "a", late.Add(2*time.Second))
	n.note("acme/r8", "a", late.Add(3*time.Second))
	if n.seen("acme/r5", "a", late.Add(4*time.Second)) || !n.seen("acme/r8", "a", late.Add(4*time.Second)) {
		t.Fatal("after the expired went, the oldest wasn't the one forgotten")
	}
}
