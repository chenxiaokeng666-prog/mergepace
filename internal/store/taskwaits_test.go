package store

import (
	"context"
	"testing"
	"time"
)

// A task's wait for a pull request is kept per repository and task (any
// case), read by any copy, saved again without a second row, ended only
// for waits saved before the list that showed the pull request closed,
// and bounded by age and count on each save (#3522).
func TestTaskWaits(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	keep := 24 * time.Hour
	read := func(repo string, most int) []TaskWait {
		t.Helper()
		got, err := db.TaskWaits(ctx, repo, most)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := read("acme/app", 10); len(got) != 0 {
		t.Fatalf("waits before any save: %v", got)
	}
	for _, bad := range []struct {
		repo, task string
		pr         int
	}{{"", "#1", 2}, {"acme/app", "", 2}, {"acme/app", "#1", 0}} {
		if err := db.SaveTaskWait(ctx, bad.repo, bad.task, bad.pr, "a.go", t0, keep, 10); err == nil {
			t.Fatalf("saved a wait with %+v", bad)
		}
	}
	if err := db.SaveTaskWait(ctx, "Acme/App", "#31", 12, "internal/a.go", t0, keep, 10); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveTaskWait(ctx, "acme/app", "LIN-4", 13, "b.go", t0.Add(time.Minute), keep, 10); err != nil {
		t.Fatal(err)
	}
	// The same wait again: one row, its first file, the later time.
	if err := db.SaveTaskWait(ctx, "acme/app", "#31", 12, "other.go", t0.Add(2*time.Minute), keep, 10); err != nil {
		t.Fatal(err)
	}
	got := read("ACME/app", 10)
	if len(got) != 2 || got[0].Task != "#31" || got[0].PR != 12 || got[0].File != "internal/a.go" || !got[0].SavedAt.Equal(t0.Add(2*time.Minute)) ||
		got[1].Task != "lin-4" || got[1].PR != 13 || got[1].Repo != "acme/app" {
		t.Fatalf("read %+v", got)
	}
	if got := read("acme/other", 10); len(got) != 0 {
		t.Fatalf("another repository's waits were read: %v", got)
	}
	if got := read("acme/app", 1); len(got) != 1 || got[0].Task != "#31" {
		t.Fatalf("most not followed: %v", got)
	}
	// A list read before the wait was saved doesn't end it; one read after
	// does, for that pull request only.
	if err := db.EndTaskWaits(ctx, "acme/app", 12, t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := read("acme/app", 10); len(got) != 2 {
		t.Fatalf("a wait saved after the list was ended: %v", got)
	}
	if err := db.EndTaskWaits(ctx, "Acme/app", 12, t0.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	// The wait had a file: it is a reservation now (#4977), made then.
	got = read("acme/app", 10)
	if len(got) != 2 || got[0].PR != 12 || !got[0].ReservedAt.Equal(t0.Add(3*time.Minute)) || !got[1].ReservedAt.IsZero() {
		t.Fatalf("after the end: %v", got)
	}
	// Ending it again keeps its first time; the claim at through takes it.
	if err := db.EndTaskWaits(ctx, "acme/app", 12, t0.Add(4*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := read("acme/app", 10); !got[0].ReservedAt.Equal(t0.Add(3 * time.Minute)) {
		t.Fatalf("ended again: %v", got)
	}
	if err := db.EndTaskReservations(ctx, "acme/app", "#31", []string{"internal/a.go"}, t0.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := read("acme/app", 10); len(got) != 2 {
		t.Fatalf("a reservation made after the claim was ended: %v", got)
	}
	for _, other := range []struct{ task, file string }{{"#32", "internal/a.go"}, {"#31", "other.go"}, {"lin-4", "b.go"}} {
		if err := db.EndTaskReservations(ctx, "acme/app", other.task, []string{other.file}, t0.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if got := read("acme/app", 10); len(got) != 2 {
		t.Fatalf("another task's reservation, another file or a wait was ended: %v", got)
	}
	if err := db.EndTaskReservations(ctx, "ACME/app", "#31", []string{"internal/a.go"}, t0.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := read("acme/app", 10); len(got) != 1 || got[0].PR != 13 {
		t.Fatalf("after the claim: %v", got)
	}
	// A wait without a file reserves nothing: it is deleted.
	if err := db.SaveTaskWait(ctx, "acme/app", "#33", 16, "", t0.Add(time.Minute), keep, 10); err != nil {
		t.Fatal(err)
	}
	if err := db.EndTaskWaits(ctx, "acme/app", 16, t0.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := read("acme/app", 10); len(got) != 1 || got[0].PR != 13 {
		t.Fatalf("a wait without a file was kept: %v", got)
	}
	// A new refusal for a reservation's pull request makes it a wait again.
	if err := db.SaveTaskWait(ctx, "acme/app", "#34", 17, "e.go", t0, keep, 10); err != nil {
		t.Fatal(err)
	}
	if err := db.EndTaskWaits(ctx, "acme/app", 17, t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveTaskWait(ctx, "acme/app", "#34", 17, "e.go", t0.Add(2*time.Minute), keep, 10); err != nil {
		t.Fatal(err)
	}
	if got := read("acme/app", 10); len(got) != 2 || got[0].Task != "#34" || !got[0].ReservedAt.IsZero() {
		t.Fatalf("saved again: %v", got)
	}
	// A reservation is dropped keep after it was made, not after its
	// wait was saved.
	if err := db.SaveTaskWait(ctx, "acme/res", "#35", 18, "f.go", t0.Add(-keep/2), keep, 10); err != nil {
		t.Fatal(err)
	}
	if err := db.EndTaskWaits(ctx, "acme/res", 18, t0.Add(keep/4)); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveTaskWait(ctx, "acme/res", "#36", 19, "g.go", t0.Add(keep), keep, 10); err != nil {
		t.Fatal(err)
	}
	if got := read("acme/res", 10); len(got) != 2 || got[1].Task != "#35" {
		t.Fatalf("a young reservation was dropped: %v", got)
	}
	if err := db.SaveTaskWait(ctx, "acme/res", "#36", 19, "g.go", t0.Add(keep+keep/4), keep, 10); err != nil {
		t.Fatal(err)
	}
	if got := read("acme/res", 10); len(got) != 1 || got[0].Task != "#36" {
		t.Fatalf("an old reservation was kept: %v", got)
	}
	// Each save drops waits older than keep and, past most, the oldest.
	if err := db.SaveTaskWait(ctx, "acme/app", "#40", 14, "c.go", t0.Add(keep+2*time.Minute), keep, 10); err != nil {
		t.Fatal(err)
	}
	if got := read("acme/app", 10); len(got) != 1 || got[0].Task != "#40" {
		t.Fatalf("an old wait or reservation was kept: %v", got)
	}
	for i := range 3 {
		if err := db.SaveTaskWait(ctx, "acme/app", "#5"+string(rune('0'+i)), 15, "d.go", t0.Add(keep+time.Duration(3+i)*time.Minute), keep, 2); err != nil {
			t.Fatal(err)
		}
	}
	if got := read("acme/app", 10); len(got) != 2 || got[0].Task != "#52" || got[1].Task != "#51" {
		t.Fatalf("past the cap: %v", got)
	}
}
