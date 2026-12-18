package agenttoken_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/store"
	"github.com/mergepace/mergepace/internal/testdb"
)

const dueKey = "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"

// sharedDB is a fresh migrated database (internal/testdb), or skips
// without MERGEPACE_TEST_DATABASE_URL.
func sharedDB(t *testing.T) *store.DB {
	t.Helper()
	url := testdb.Fresh(t, store.SchemaKey(), func(ctx context.Context, url string) error {
		db, err := store.Open(ctx, url)
		if err == nil {
			db.Close()
		}
		return err
	})
	db, err := store.Open(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}

// requestsCopy is a server copy in requests mode on db's keys.
func requestsCopy(t *testing.T, db *store.DB, now time.Time) *agenttoken.Registry {
	t.Helper()
	r := &agenttoken.Registry{Requests: true}
	r.WaitForSaved()
	if err := r.UseBackend(context.Background(), db.Keys(), now); err != nil {
		t.Fatal(err)
	}
	return r
}

// #4915: in requests mode (no KeepFresh timer), a key cancelled on one
// server copy is refused on another sharing the database: once the
// refresh job runs there, and also when it hasn't run and the last
// refresh is stale.
func TestRequestsModeCancelReachesOtherCopy(t *testing.T) {
	t.Parallel()
	db := sharedDB(t)
	ctx := context.Background()
	s, err := agenttoken.NewSigner(dueKey)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	a, b := requestsCopy(t, db, now), requestsCopy(t, db, now)

	newKey := func(at time.Time) (string, agenttoken.Claims) {
		tok, c, err := s.Make("acme/app", "octo", at)
		if err != nil {
			t.Fatal(err)
		}
		if err := a.Add(c, at); err != nil {
			t.Fatal(err)
		}
		if _, err := b.CheckContext(ctx, s, tok, at); err != nil {
			t.Fatalf("copy b, key made on a: %v", err)
		}
		return tok, c
	}

	// The job runs on b after the cancel.
	tok, c := newKey(now)
	if _, err := a.Cancel(c.Nonce, "admin", now); err != nil {
		t.Fatal(err)
	}
	at := now.Add(time.Minute)
	if _, err := b.RefreshDue(ctx, "", at); err != nil {
		t.Fatal(err)
	}
	if got, ok := b.Get(c.Nonce); !ok || got.Cancelled.IsZero() {
		t.Fatalf("copy b's record after the job: %+v %v, want cancelled", got, ok)
	}
	if _, err := b.CheckContext(ctx, s, tok, at); !errors.Is(err, agenttoken.ErrCancelled) {
		t.Fatalf("copy b after the job: %v, want ErrCancelled", err)
	}

	// No job since, and b's last refresh is stale: the check refreshes.
	tok, c = newKey(at)
	if _, err := a.Cancel(c.Nonce, "admin", at); err != nil {
		t.Fatal(err)
	}
	late := at.Add(agenttoken.KeepFreshEvery)
	if _, err := b.CheckContext(ctx, s, tok, late); !errors.Is(err, agenttoken.ErrCancelled) {
		t.Fatalf("copy b, stale, no job: %v, want ErrCancelled", err)
	}
	if got, ok := b.Get(c.Nonce); !ok || got.Cancelled.IsZero() {
		t.Fatalf("copy b's record after the stale check: %+v %v, want cancelled", got, ok)
	}
}
