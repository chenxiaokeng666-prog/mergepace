package store

import (
	"context"
	"testing"
	"time"
)

// A settings change and a repository ID drop each notify the changed
// channel (#3510), the settings one when its transaction commits.
func TestChangedNotices(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	got := make(chan string, 8)
	connected := make(chan struct{}, 1)
	go Listen(ctx, db.pool.Config().ConnString(), []string{ChangedChannel},
		func(ch, p string) {
			if ch == ChangedChannel {
				got <- p
			}
		}, func() { connected <- struct{}{} }, func(error) {})
	select {
	case <-connected:
	case <-time.After(10 * time.Second):
		t.Fatal("not listening")
	}
	want := func(kind string) {
		t.Helper()
		select {
		case p := <-got:
			if p != kind {
				t.Fatalf("notice %q, want %q", p, kind)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no %q notice", kind)
		}
	}
	if err := db.AddRepoIDDrops(ctx, "github.com", []RepoIDDrop{{Name: "acme/app", At: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	want(ChangedRepoIDs)

	tx, err := db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var v int64
	if err := bumpVersion(ctx, tx, &v); err != nil {
		t.Fatal(err)
	}
	// Nothing before the commit: a notice sent now by another session
	// arrives first, and the change's own notice is not ahead of it.
	if err := db.NotifyChanged(ctx, ChangedRepoIDs); err != nil {
		t.Fatal(err)
	}
	want(ChangedRepoIDs)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	want(ChangedSettings)

	// A rolled back change tells nobody.
	tx, err = db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := bumpVersion(ctx, tx, &v); err != nil {
		t.Fatal(err)
	}
	_ = tx.Rollback(ctx)
	if err := db.NotifyChanged(ctx, ChangedRepoIDs); err != nil {
		t.Fatal(err)
	}
	want(ChangedRepoIDs)
}
