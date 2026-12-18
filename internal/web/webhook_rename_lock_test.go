package web

import (
	"context"
	"errors"
	"net/http"
	"runtime"
	"sync"
	"testing"
	"time"
)

// lockingLaunchers is renamingLaunchers that takes the rename lock with
// lock, as the server's launcher store does in the database.
type lockingLaunchers struct {
	*renamingLaunchers
	lock func(ctx context.Context, host, id string) (func(), error)
}

func (l lockingLaunchers) LockRename(ctx context.Context, host, id string) (func(), error) {
	return l.lock(ctx, host, id)
}

// Two copies on one database, while a third holds the repository's lock
// in the database (mid-rename): neither asks GitHub or moves anything
// until it lets go, then both apply, one after the other.
func TestWebhookRenameLockedAcrossCopies(t *testing.T) {
	t.Parallel()

	db, lockWaiting := lockDB(t)
	const id = "3379" // a repository of its own: no other test waits for its lock
	var reads readCount
	a, aURL, aStore, aIDs := renameCopy(t, db, &reads)
	b, bURL, bStore, bIDs := renameCopy(t, db, &reads)
	aIDs.set("acme/moved", id)
	bIDs.set("acme/moved", id)
	host := a.GitHub.Host()
	other, err := db.LockRename(context.Background(), host, id)
	if err != nil {
		t.Fatal(err)
	}
	released := sync.OnceFunc(other)
	defer released()

	codes := make(chan int, 2)
	body := renameBody(id, "acme/moved")
	for _, url := range []string{aURL, bURL} {
		go func() { codes <- deliver(t, url, "repository", body, sign("s3cret", body)) }()
	}
	// One copy waits in the database, the other for it in memory (both
	// copies are in this process); if they never do, fail rather than hang.
	key := host + "/" + id
	for giveUp := time.Now().Add(5 * time.Second); !lockWaiting() || renameLocks.waiting(key) < 2; runtime.Gosched() {
		if time.Now().After(giveUp) {
			released()
			t.Fatalf("the deliveries never waited for the other copy's lock (%d waiting in memory)", renameLocks.waiting(key))
		}
		if n := reads.count(); n != 0 {
			released()
			t.Fatalf("GitHub was asked %d times while another copy held the repository's lock", n)
		}
	}
	if n := reads.count(); n != 0 {
		released()
		t.Fatalf("GitHub was asked %d times while another copy held the repository's lock", n)
	}
	if saved(aStore)+saved(bStore) != 0 {
		released()
		t.Fatal("a rename was saved while another copy held the repository's lock")
	}
	released()
	for range 2 {
		if code := <-codes; code != http.StatusNoContent {
			t.Fatalf("delivery: %d", code)
		}
	}
	for name, app := range map[string]*Server{"a": a, "b": b} {
		if got, err := app.RepoIDs.Current(context.Background(), "acme/moved"); err != nil || got != id {
			t.Fatalf("copy %s: acme/moved's ID %q %v", name, got, err)
		}
	}
	if aStore.renames != 1 || bStore.renames != 1 {
		t.Fatalf("saved %d and %d times, want once on each copy", aStore.renames, bStore.renames)
	}
	if n := renameLocks.waiting(key); n != 0 {
		t.Fatalf("the lock is still kept for %d after both deliveries", n)
	}
}

// Another repository's rename doesn't wait for a repository's lock held
// in the database; a lock not taken within the rename's time fails the
// delivery with nothing asked or moved.
func TestWebhookRenameLockOtherRepoAndTimeout(t *testing.T) {
	t.Parallel()

	db := sharedDB(t)
	const held, free = "33791", "33792"
	var reads readCount
	app, base, st, h := renameCopy(t, db, &reads)
	h.set("acme/held", held)
	h.set("acme/free", free)
	host := app.GitHub.Host()
	other, err := db.LockRename(context.Background(), host, held)
	if err != nil {
		t.Fatal(err)
	}
	defer other()

	body := renameBody(free, "acme/free")
	if code := deliver(t, base, "repository", body, sign("s3cret", body)); code != http.StatusNoContent {
		t.Fatalf("another repository's rename: %d", code)
	}
	if got, err := app.RepoIDs.Current(context.Background(), "acme/free"); err != nil || got != free || st.renames != 1 {
		t.Fatalf("another repository's rename: ID %q %v, %d saved", got, err, st.renames)
	}

	ctx, cancel := context.WithDeadline(context.Background(), time.Unix(0, 0)) // renameWait, run out
	defer cancel()
	reads0 := reads.count()
	if err := app.renameRepo(ctx, app.Now(), &webhookRepo{ID: 33791, FullName: "acme/held"}, "", false, true); !errors.Is(err, errRenameUnconfirmed) {
		t.Fatalf("lock held elsewhere until the deadline: %v, want errRenameUnconfirmed", err)
	}
	if reads.count() != reads0 || st.renames != 1 {
		t.Fatal("a rename that didn't get the lock asked GitHub or saved")
	}
	if n := renameLocks.waiting(host + "/" + held); n != 0 {
		t.Fatalf("the lock is still kept for %d after giving up", n)
	}
}

// A rename lock the database can't give (not connected just now) fails
// the delivery, with nothing asked or moved: it's redelivered rather than
// applied without the other copies' lock.
func TestWebhookRenameLockFailsClosed(t *testing.T) {
	t.Parallel()

	app, base, st, h, repos, nonce := renameServer(t)
	h.set("acme/new", "42")
	app.Launch.Store = lockingLaunchers{renamingLaunchers: st, lock: func(context.Context, string, string) (func(), error) {
		return nil, ErrNoDatabase
	}}
	var reads readCount
	repos.mu.Lock()
	repos.onRead = func(context.Context, string) { reads.add() }
	repos.mu.Unlock()
	body := `{"action":"renamed","repository":{"id":42,"full_name":"acme/new","default_branch":"main"},"installation":{"id":7},"changes":{"repository":{"name":{"from":"app"}}}}`
	if code := deliver(t, base, "repository", body, sign("s3cret", body)); code != http.StatusServiceUnavailable {
		t.Fatalf("no lock: %d, want 503", code)
	}
	if got := where(app, st, nonce); got != "acme/app acme/app acme/app" || st.renames != 0 || reads.count() != 0 {
		t.Fatalf("without the lock: kept under %q, %d saved, GitHub asked %d times; want nothing", got, st.renames, reads.count())
	}
}
