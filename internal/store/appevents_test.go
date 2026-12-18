package store

import (
	"context"
	"slices"
	"testing"
)

// The app's events are one row per app: a save replaces it, a drop
// leaves nothing known, and another app has its own.
func TestAppEvents(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	if _, _, found, err := db.AppEvents(ctx, 7); err != nil || found {
		t.Fatalf("nothing saved yet: %v %v", found, err)
	}
	if err := db.SaveAppEvents(ctx, 7, []string{"merge_group", "push"}, "https://example.com/settings"); err != nil {
		t.Fatal(err)
	}
	ev, settings, found, err := db.AppEvents(ctx, 7)
	if err != nil || !found || !slices.Equal(ev, []string{"merge_group", "push"}) || settings != "https://example.com/settings" {
		t.Fatalf("first save: %v %q %v %v", ev, settings, found, err)
	}
	if err := db.SaveAppEvents(ctx, 7, nil, ""); err != nil {
		t.Fatal(err)
	}
	if ev, _, found, err := db.AppEvents(ctx, 7); err != nil || !found || len(ev) != 0 {
		t.Fatalf("no events saved: %v %v %v", ev, found, err)
	}
	if _, _, found, _ := db.AppEvents(ctx, 8); found {
		t.Fatal("another app has events")
	}
	if err := db.DropAppEvents(ctx, 7); err != nil {
		t.Fatal(err)
	}
	if _, _, found, err := db.AppEvents(ctx, 7); err != nil || found {
		t.Fatalf("after drop: %v %v", found, err)
	}
	if err := db.SaveAppEvents(ctx, 0, nil, ""); err == nil {
		t.Fatal("saved without an app ID")
	}
}
