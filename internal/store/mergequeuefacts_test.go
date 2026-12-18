package store

import (
	"context"
	"testing"
)

// The merge queue fact is kept per repository (any case) and event: a new
// head replaces the one saved before, and another event is its own.
func TestMergeQueueCI(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	if _, _, found, err := db.MergeQueueCI(ctx, "acme/app", "queued"); err != nil || found {
		t.Fatalf("nothing saved yet: %v %v", found, err)
	}
	if err := db.SaveMergeQueueCI(ctx, "Acme/App", "queued", "c1", "no"); err != nil {
		t.Fatal(err)
	}
	if commit, ci, found, err := db.MergeQueueCI(ctx, "acme/app", "queued"); err != nil || !found || commit != "c1" || ci != "no" {
		t.Fatalf("first save: %q %q %v %v", commit, ci, found, err)
	}
	if err := db.SaveMergeQueueCI(ctx, "acme/app", "queued", "c2", "yes"); err != nil {
		t.Fatal(err)
	}
	if commit, ci, _, err := db.MergeQueueCI(ctx, "ACME/app", "queued"); err != nil || commit != "c2" || ci != "yes" {
		t.Fatalf("new head: %q %q %v", commit, ci, err)
	}
	if _, _, found, _ := db.MergeQueueCI(ctx, "acme/app", "other"); found {
		t.Fatal("another event has a fact")
	}
	if _, _, found, _ := db.MergeQueueCI(ctx, "acme/other", "queued"); found {
		t.Fatal("another repository has a fact")
	}
	if err := db.SaveMergeQueueCI(ctx, "acme/app", "queued", "", "yes"); err == nil {
		t.Fatal("saved without a commit")
	}
}
