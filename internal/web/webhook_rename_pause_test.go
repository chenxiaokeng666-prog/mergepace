package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/launcher"
)

// byIDLaunchers is renamingLaunchers that also finds launchers by code
// host and ID (RepoLaunchersByIDReader), and notes which were paused when
// the rename was saved.
type byIDLaunchers struct {
	*renamingLaunchers
	unknown        bool            // answers launcher.ErrRepoIDUnknown
	readFails      error           // when set, reading by ID fails with it
	page           int             // when set, at most this many per read, as the database's cap
	reads          int             // reads by ID, under mu
	pausedAtRename map[string]bool // by launcher ID, under mu
	// onPause, when set, is called (under mu) before a launcher is paused;
	// false answers "not found there" without pausing it.
	onPause func(repo, id string) bool
}

// RepoLaunchersByID gives the launchers not paused, oldest ID first, as
// the database does.
func (b *byIDLaunchers) RepoLaunchersByID(_ context.Context, host, id string) ([]launcher.Launcher, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.reads++
	if b.unknown {
		return nil, launcher.ErrRepoIDUnknown
	}
	if b.readFails != nil {
		return nil, b.readFails
	}
	var out []launcher.Launcher
	for _, l := range b.saved {
		if l.Host == host && l.RepoID == id && !l.Paused {
			out = append(out, l)
		}
	}
	slices.SortFunc(out, func(a, b launcher.Launcher) int { return strings.Compare(a.ID, b.ID) })
	if b.page > 0 && len(out) > b.page {
		out = out[:b.page]
	}
	return out, nil
}

func (b *byIDLaunchers) SetLauncherPaused(ctx context.Context, repo, id string, paused bool) (bool, error) {
	b.mu.Lock()
	on := b.onPause
	if on != nil && !on(repo, id) {
		b.mu.Unlock()
		return false, nil
	}
	b.mu.Unlock()
	return b.renamingLaunchers.SetLauncherPaused(ctx, repo, id, paused)
}

func (b *byIDLaunchers) RenameRepo(ctx context.Context, host, id, newName string) (int64, error) {
	b.mu.Lock()
	b.pausedAtRename = map[string]bool{}
	for k, l := range b.saved {
		b.pausedAtRename[k] = l.Paused
	}
	b.mu.Unlock()
	return b.renamingLaunchers.RenameRepo(ctx, host, id, newName)
}

// A transfer pauses the repository's launchers by code host and ID before
// anything moves, under any name: one kept under a name the delivery
// doesn't name (an earlier rename never applied) included. A pause that
// fails moves nothing. A store that can't tell the ID keeps the pause by
// the old and new names, and the one after the move (#2319).
func TestWebhookRepositoryTransferPausesByIDFirst(t *testing.T) {
	t.Parallel()

	// No changes.owner: the delivery names only the new name.
	body := `{"action":"transferred","repository":{"id":42,"full_name":"other/new","default_branch":"main"},"installation":{"id":7}}`
	setUp := func(unknown bool) (*renamingLaunchers, *byIDLaunchers, string) {
		app, base, store, h, _, _ := renameServer(t)
		h.set("other/new", "42")
		store.mu.Lock()
		store.saved["l3"] = launcher.Launcher{ID: "l3", Repo: "acme/older", Host: app.GitHub.Host(), RepoID: "42", Kind: "pasted"}
		store.mu.Unlock()
		byID := &byIDLaunchers{renamingLaunchers: store, unknown: unknown}
		app.Launch.Store = byID
		return store, byID, base
	}
	launcherAt := func(store *renamingLaunchers, id string) launcher.Launcher {
		store.mu.Lock()
		defer store.mu.Unlock()
		return store.saved[id]
	}

	store, byID, base := setUp(false)
	store.mu.Lock()
	store.pauseFails = true
	store.mu.Unlock()
	if code := deliverAs(t, base, "d-transfer-2319", "repository", body, sign("s3cret", body)); code != http.StatusServiceUnavailable {
		t.Fatalf("transfer with a failing pause: %d, want 503", code)
	}
	if l := launcherAt(store, "l3"); store.renames != 0 || l.Repo != "acme/older" || l.Paused {
		t.Fatalf("a failing pause: %d database renames, the third name's launcher %+v; want nothing moved or changed", store.renames, l)
	}
	store.mu.Lock()
	store.pauseFails = false
	store.mu.Unlock()
	if code := deliverAs(t, base, "d-transfer-2319", "repository", body, sign("s3cret", body)); code != http.StatusNoContent {
		t.Fatalf("redelivered: %d", code)
	}
	byID.mu.Lock()
	before := fmt.Sprint(byID.pausedAtRename)
	byID.mu.Unlock()
	if before != "map[l1:true l3:true]" {
		t.Fatalf("paused when the rename was saved: %s; want both launchers paused first", before)
	}
	for _, id := range []string{"l1", "l3"} {
		if l := launcherAt(store, id); l.Repo != "other/new" || !l.Paused {
			t.Fatalf("after the transfer, %s: %+v; want under other/new, paused", id, l)
		}
	}

	// The ID can't be told: as before, the third name's launcher is
	// paused once it has moved, never left running.
	store, byID, base = setUp(true)
	if code := deliver(t, base, "repository", body, sign("s3cret", body)); code != http.StatusNoContent {
		t.Fatalf("transferred, ID unknown to the store: %d", code)
	}
	byID.mu.Lock()
	before = fmt.Sprint(byID.pausedAtRename)
	byID.mu.Unlock()
	if before != "map[l1:false l3:false]" {
		t.Fatalf("paused when the rename was saved: %s; want neither (no name the delivery gives holds them)", before)
	}
	for _, id := range []string{"l1", "l3"} {
		if l := launcherAt(store, id); l.Repo != "other/new" || !l.Paused {
			t.Fatalf("after the transfer, %s: %+v; want under other/new, paused", id, l)
		}
	}
}

// #2338: a transfer whose by-ID read fails answers 503 and moves nothing,
// nor pauses anything; launchers are paused a page at a time, read again
// until none is left; one that another server copy moved while it was
// being paused is found again under its new name and paused before the
// move; one that never pauses fails the delivery rather than moving
// unpaused.
func TestWebhookRepositoryTransferPauseByIDFailsClosed(t *testing.T) {
	t.Parallel()

	body := `{"action":"transferred","repository":{"id":42,"full_name":"other/new","default_branch":"main"},"installation":{"id":7}}`
	setUp := func() (*renamingLaunchers, *byIDLaunchers, string) {
		app, base, store, h, _, _ := renameServer(t)
		h.set("other/new", "42")
		store.mu.Lock()
		store.saved["l3"] = launcher.Launcher{ID: "l3", Repo: "acme/older", Host: app.GitHub.Host(), RepoID: "42", Kind: "pasted"}
		store.mu.Unlock()
		byID := &byIDLaunchers{renamingLaunchers: store}
		app.Launch.Store = byID
		return store, byID, base
	}
	state := func(store *renamingLaunchers) string {
		store.mu.Lock()
		defer store.mu.Unlock()
		return fmt.Sprintf("%d %s:%v %s:%v", store.renames, store.saved["l1"].Repo, store.saved["l1"].Paused, store.saved["l3"].Repo, store.saved["l3"].Paused)
	}

	// The read fails (not "ID unknown"): 503, nothing moved or paused.
	store, byID, base := setUp()
	byID.readFails = errors.New("connection refused")
	if code := deliver(t, base, "repository", body, sign("s3cret", body)); code != http.StatusServiceUnavailable {
		t.Fatalf("by-ID read failing: %d, want 503", code)
	}
	if got := state(store); got != "0 acme/app:false acme/older:false" {
		t.Fatalf("a failing read left %q; want nothing renamed, moved or paused", got)
	}

	// A page at a time, and l3 moved by another copy mid-pause: read
	// again, paused under its new name, then everything moves.
	store, byID, base = setUp()
	byID.page = 1
	moved := false
	byID.onPause = func(repo, id string) bool {
		if id == "l3" && !moved {
			moved = true
			l := byID.saved["l3"]
			l.Repo = "acme/elsewhere"
			byID.saved["l3"] = l
			return false
		}
		return true
	}
	if code := deliver(t, base, "repository", body, sign("s3cret", body)); code != http.StatusNoContent {
		t.Fatalf("transfer paging through: %d", code)
	}
	byID.mu.Lock()
	before, reads, wasMoved := fmt.Sprint(byID.pausedAtRename), byID.reads, moved
	byID.mu.Unlock()
	if before != "map[l1:true l3:true]" || !wasMoved {
		t.Fatalf("paused when the rename was saved: %s (moved mid-pause: %v); want both paused first", before, wasMoved)
	}
	if reads < 4 { // l1, l3 (moved), l3 again, none left
		t.Fatalf("%d reads by ID; want the list read again until none is left", reads)
	}
	if got := state(store); got != "1 other/new:true other/new:true" {
		t.Fatalf("after the transfer: %q", got)
	}

	// l3 never pauses: 503, nothing moved, after a bounded number of reads.
	store, byID, base = setUp()
	byID.onPause = func(repo, id string) bool { return id != "l3" }
	if code := deliver(t, base, "repository", body, sign("s3cret", body)); code != http.StatusServiceUnavailable {
		t.Fatalf("a launcher that never pauses: %d, want 503", code)
	}
	if got := state(store); got != "0 acme/app:true acme/older:false" {
		t.Fatalf("a launcher that never paused: %q; want nothing renamed or moved", got)
	}
	byID.mu.Lock()
	reads = byID.reads
	byID.mu.Unlock()
	if reads != pauseByIDPasses {
		t.Fatalf("%d reads by ID, want %d", reads, pauseByIDPasses)
	}
}
