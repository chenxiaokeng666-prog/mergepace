package store

import (
	"context"
	"testing"
	"time"
)

// A task is held for one start at a time, and a start holds one task; a
// hold past its end frees both, holds are per repository (any case), and
// ending one frees its task.
func TestStartHolds(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	until := t0.Add(10 * time.Minute)
	save := func(repo, start, task string, now time.Time) bool {
		t.Helper()
		ok, err := db.SaveStartHold(ctx, repo, StartHold{Start: start, Task: task, Until: until}, now)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !save("Acme/App", "S-AAAA1111", "#40", t0) {
		t.Fatal("first hold refused")
	}
	if save("acme/app", "s-bbbb2222", "#40", t0) {
		t.Fatal("a task held for two starts")
	}
	if save("acme/app", "s-aaaa1111", "#41", t0) {
		t.Fatal("a start holding two tasks")
	}
	if !save("acme/other", "s-bbbb2222", "#40", t0) {
		t.Fatal("another repository's hold refused")
	}
	got, err := db.StartHolds(ctx, "acme/app", t0)
	if err != nil || len(got) != 1 || got[0].Start != "s-aaaa1111" || got[0].Task != "#40" || !got[0].Until.Equal(until) {
		t.Fatalf("holds %+v, %v", got, err)
	}
	// Past its end it isn't live, and the task can be held again.
	if got, err := db.StartHolds(ctx, "acme/app", until); err != nil || len(got) != 0 {
		t.Fatalf("after its end: %+v, %v", got, err)
	}
	if !save("acme/app", "s-bbbb2222", "#40", until) {
		t.Fatal("an ended hold still holds its task")
	}
	if err := db.EndStartHold(ctx, "acme/app", "S-BBBB2222"); err != nil {
		t.Fatal(err)
	}
	if got, err := db.StartHolds(ctx, "acme/app", t0); err != nil || len(got) != 0 {
		t.Fatalf("after ending it: %+v, %v", got, err)
	}
	if !save("acme/app", "s-cccc3333", "#40", t0) {
		t.Fatal("an ended hold's task can't be held again")
	}
	if _, err := db.SaveStartHold(ctx, "acme/app", StartHold{Start: "s-dddd4444"}, t0); err == nil {
		t.Fatal("a hold with no task saved")
	}
}
