package store

import (
	"bytes"
	"context"
	"testing"
	"time"
)

// The Report's kept list (#3452): one row per repository (any letter
// case), replaced on save, dropped with the old replay jobs.
func TestReplayLists(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	if _, found, err := db.ReplayList(ctx, "acme/app"); err != nil || found {
		t.Fatalf("nothing saved yet: %v %v", found, err)
	}
	if err := db.SaveReplayList(ctx, "Acme/App", []byte("one"), t0); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveReplayList(ctx, "acme/app", []byte("two"), t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	data, found, err := db.ReplayList(ctx, "ACME/app")
	if err != nil || !found || !bytes.Equal(data, []byte("two")) {
		t.Fatalf("got %q %v %v, want the newer list", data, found, err)
	}
	if err := db.SaveReplayList(ctx, "acme/app", nil, t0); err == nil {
		t.Fatal("saved an empty list")
	}
	if _, err := db.DeleteOldReplayJobs(ctx, t0.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, found, _ := db.ReplayList(ctx, "acme/app"); found {
		t.Fatal("an old list was kept")
	}
}
