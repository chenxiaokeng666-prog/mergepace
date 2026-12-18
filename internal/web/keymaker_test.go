package web

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
)

// sharedKeys is an agenttoken.Backend in memory: the database the server
// copies share, holding keys made on another copy.
type sharedKeys struct {
	mu    sync.Mutex
	rows  map[string]agenttoken.Issued
	reads int // Keys calls
	// asked counts the Keys calls that asked for each nonce.
	asked map[string]int
}

func (k *sharedKeys) Insert(_ context.Context, t agenttoken.Issued, _ time.Time) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if _, ok := k.rows[t.Nonce]; !ok {
		k.rows[t.Nonce] = t
	}
	return nil
}

func (k *sharedKeys) Keys(_ context.Context, nonces []string) ([]agenttoken.Issued, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.reads++
	if k.asked == nil {
		k.asked = map[string]int{}
	}
	var out []agenttoken.Issued
	for _, n := range nonces {
		k.asked[n]++
		if t, ok := k.rows[n]; ok {
			out = append(out, t)
		}
	}
	return out, nil
}

func (k *sharedKeys) Changed(context.Context, time.Time, time.Time) ([]agenttoken.Issued, time.Time, error) {
	return nil, time.Now(), nil // nothing yet when this copy starts
}

func (k *sharedKeys) Cancel(context.Context, string, string, int64, time.Time) (agenttoken.Issued, bool, error) {
	return agenttoken.Issued{}, false, nil
}

func (k *sharedKeys) CancelParent(context.Context, string, string, time.Time) ([]string, error) {
	return nil, nil
}

func (k *sharedKeys) SetLostAdmin(context.Context, string, time.Time) (time.Time, bool, error) {
	return time.Time{}, false, nil
}

// A claim held through a key made on another server copy: keyMaker first
// says unknown (the claims then let only the holder take it over), reads
// the key from the database apart from the claims' transaction, and knows
// its maker at the next try. A key nobody holds stays unknown.
func TestKeyMakerReadsAnotherCopysKey(t *testing.T) {
	t.Parallel()

	_, app := connectorApp(t, "write")
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	now := time.Now()
	db := &sharedKeys{rows: map[string]agenttoken.Issued{}}
	if err := app.Issued.UseBackend(context.Background(), db, now); err != nil {
		t.Fatal(err)
	}
	other := &agenttoken.Registry{}
	if err := other.UseBackend(context.Background(), db, now); err != nil {
		t.Fatal(err)
	}
	_, c, _ := app.Tokens.MakeBy("acme/app", "octo", 7, now)
	if err := other.Add(c, now); err != nil { // made through the other copy
		t.Fatal(err)
	}
	if _, ok := app.keyMaker(c.Nonce); ok {
		t.Fatal("keyMaker of a key not read here yet: want unknown at first")
	}
	var id int64
	waitUntil(t, "keyMaker to read the other copy's key", func() bool {
		var ok bool
		id, ok = app.keyMaker(c.Nonce)
		return ok
	})
	if id != 7 {
		t.Fatalf("keyMaker = %d, want 7", id)
	}
	if _, ok := app.keyMaker("gone"); ok {
		t.Fatal("keyMaker of a key nobody holds: want unknown")
	}
}

// keyMaker reads at most maxKeyLoads keys at once.
func TestKeyMakerLoadsAreBounded(t *testing.T) {
	t.Parallel()

	app := &Server{Issued: &agenttoken.Registry{}}
	app.keyLoadMu.Lock()
	app.keyLoads = map[string]bool{}
	for i := range maxKeyLoads {
		app.keyLoads[string(rune('a'+i))] = true
	}
	app.keyLoadMu.Unlock()
	app.loadKey("one-more")
	app.keyLoadMu.Lock()
	defer app.keyLoadMu.Unlock()
	if app.keyLoads["one-more"] || len(app.keyLoads) != maxKeyLoads {
		t.Fatalf("%d reads at once, want at most %d", len(app.keyLoads), maxKeyLoads)
	}
}

// The server lets the claims read ahead the keys a take-over needs
// (KeyPrefetch, set by Handler next to KeyMaker): a key made through
// another server copy is known at the first try, not only after a
// background read.
func TestKeyPrefetchReadsAnotherCopysKey(t *testing.T) {
	t.Parallel()

	_, app := connectorApp(t, "write")
	if app.Router == nil || app.Router.Leases == nil || app.Router.Leases.KeyPrefetch == nil {
		t.Fatal("Handler didn't set KeyPrefetch")
	}
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	now := time.Now()
	db := &sharedKeys{rows: map[string]agenttoken.Issued{}}
	if err := app.Issued.UseBackend(context.Background(), db, now); err != nil {
		t.Fatal(err)
	}
	other := &agenttoken.Registry{}
	if err := other.UseBackend(context.Background(), db, now); err != nil {
		t.Fatal(err)
	}
	_, c, _ := app.Tokens.MakeBy("acme/app", "octo", 7, now)
	if err := other.Add(c, now); err != nil { // made through the other copy
		t.Fatal(err)
	}
	db.mu.Lock()
	before := db.reads
	db.mu.Unlock()
	app.Router.Leases.KeyPrefetch(context.Background(), []string{c.Nonce, "gone"})
	db.mu.Lock()
	if db.reads != before+1 {
		t.Errorf("read ahead in %d queries, want 1", db.reads-before)
	}
	db.mu.Unlock()
	if id, ok := app.Issued.Held(c.Nonce); !ok || id.MakerID != 7 {
		t.Fatalf("after the read ahead: %+v %v, want made by 7", id, ok)
	}
	if _, ok := app.keyMaker("gone"); ok {
		t.Fatal("a key nobody holds: want unknown")
	}
	// Ended: nothing more is read. Counted by key, so the background read
	// keyMaker started for "gone" above, which may land at any time, can't
	// make it fail (#2220).
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	app.keyPrefetch(ctx, []string{"other"})
	db.mu.Lock()
	defer db.mu.Unlock()
	if n := db.asked["other"]; n != 0 {
		t.Fatalf("read %d times after the context ended", n)
	}
}
