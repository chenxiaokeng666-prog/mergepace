package store

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

// Paths kept for a task are kept per repository and task (any case), read
// by any copy (so they survive a restart), replaced by a later keep,
// bounded by count on each keep, and dropped by task (#4123).
func TestKeptTaskPaths(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	read := func(repo string, most int) []TaskPaths {
		t.Helper()
		got, err := db.KeptTaskPaths(ctx, repo, most)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := read("acme/app", 10); len(got) != 0 {
		t.Fatalf("kept before any keep: %v", got)
	}
	for _, bad := range []struct {
		repo, task string
		paths      []string
		most       int
	}{{"", "#1", []string{"a.go"}, 10}, {"acme/app", "", []string{"a.go"}, 10}, {"acme/app", "#1", nil, 10}, {"acme/app", "#1", []string{"a.go"}, 0}} {
		if err := db.KeepTaskPaths(ctx, bad.repo, bad.task, bad.paths, "octo", t0, bad.most); err == nil {
			t.Fatalf("kept %+v", bad)
		}
	}
	if err := db.KeepTaskPaths(ctx, "Acme/App", "#31", []string{"internal/a/**", "b.go"}, "octo", t0, 10); err != nil {
		t.Fatal(err)
	}
	if err := db.KeepTaskPaths(ctx, "acme/app", "LIN-4", []string{"c.go"}, "hubot", t0.Add(time.Minute), 10); err != nil {
		t.Fatal(err)
	}
	// The same task again: one row, the new paths.
	if err := db.KeepTaskPaths(ctx, "acme/app", "#31", []string{"d.go"}, "octo", t0.Add(2*time.Minute), 10); err != nil {
		t.Fatal(err)
	}
	got := read("ACME/app", 10)
	if len(got) != 2 || got[0].Task != "#31" || !slices.Equal(got[0].Paths, []string{"d.go"}) || got[0].KeptBy != "octo" || !got[0].KeptAt.Equal(t0.Add(2*time.Minute)) ||
		got[1].Task != "lin-4" || got[1].Repo != "acme/app" || !slices.Equal(got[1].Paths, []string{"c.go"}) {
		t.Fatalf("read %+v", got)
	}
	if got := read("acme/other", 10); len(got) != 0 {
		t.Fatalf("another repository's paths were read: %v", got)
	}
	if got := read("acme/app", 1); len(got) != 1 || got[0].Task != "#31" {
		t.Fatalf("most not followed: %v", got)
	}
	// Past the cap, the oldest goes.
	if err := db.KeepTaskPaths(ctx, "acme/app", "#40", []string{"e.go"}, "octo", t0.Add(3*time.Minute), 2); err != nil {
		t.Fatal(err)
	}
	if got := read("acme/app", 10); len(got) != 2 || got[0].Task != "#40" || got[1].Task != "#31" {
		t.Fatalf("cap not kept: %+v", got)
	}
	if err := db.DropTaskPaths(ctx, "acme/app", nil); err != nil {
		t.Fatal(err)
	}
	if err := db.DropTaskPaths(ctx, "ACME/App", []string{"#31", "#99"}); err != nil {
		t.Fatal(err)
	}
	if got := read("acme/app", 10); len(got) != 1 || got[0].Task != "#40" {
		t.Fatalf("after drop: %+v", got)
	}
}

// A task's first claim is read back from the saved events, whatever came
// after it, so its Paths are known after a restart and after it left the
// newest events (#4325): the oldest claim_granted of exactly that task in
// the repository (any case), with its paths; a claim saved without paths
// covers every file.
func TestFirstTaskClaim(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	read := func(repo, task string) (events.Event, bool) {
		t.Helper()
		e, found, err := db.FirstTaskClaim(ctx, repo, task)
		if err != nil {
			t.Fatal(err)
		}
		return e, found
	}
	if _, found := read("acme/app", "#7"); found {
		t.Fatal("a claim was found before any was saved")
	}
	evs := []events.Event{
		{At: t0.Add(-time.Hour), Repo: "acme/app", Kind: events.ClaimReleased, Agent: "b0", Task: "#7"},
		{At: t0, Repo: "Acme/App", Kind: events.ClaimGranted, Agent: "b1", Task: "#7", Paths: events.ClaimPaths([]string{"internal/a/**", "b.go"})},
		{At: t0.Add(time.Hour), Repo: "acme/app", Kind: events.ClaimGranted, Agent: "b2", Task: "#7", Paths: events.ClaimPaths([]string{"c.go"})},
		{At: t0.Add(-2 * time.Hour), Repo: "acme/other", Kind: events.ClaimGranted, Agent: "b3", Task: "#7", Paths: events.ClaimPaths([]string{"z.go"})},
		{At: t0.Add(-2 * time.Hour), Repo: "acme/app", Kind: events.ClaimGranted, Agent: "b4", Task: "#70", Paths: events.ClaimPaths([]string{"y.go"})},
		{At: t0, Repo: "acme/app", Kind: events.ClaimGranted, Agent: "b5", Task: "Fix-Login"},
	}
	if err := db.AddEvents(ctx, evs, t0.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	e, found := read("ACME/app", "#7")
	if !found || e.Agent != "b1" || !e.At.Equal(t0) || !slices.Equal(e.Paths.List(), []string{"internal/a/**", "b.go"}) {
		t.Fatalf("first claim of #7: %+v, %v", e, found)
	}
	if e, found := read("acme/app", "Fix-Login"); !found || e.Paths != events.AllPaths {
		t.Fatalf("a claim saved without paths: %+v, %v", e, found)
	}
	for _, task := range []string{"fix-login", "", "#8"} {
		if e, found := read("acme/app", task); found {
			t.Fatalf("task %q read %+v", task, e)
		}
	}
	if _, found := read("", "#7"); found {
		t.Fatal("a claim was found with no repository")
	}
}

// TaskAddedPaths is the files the agents of exactly that task in the
// repository (any case) added to their claims, each once, in the order
// they were added, after a restart (#4389): an event saved without paths
// adds nothing, and the read stops at most events.
func TestTaskAddedPaths(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	read := func(repo, task string, most int) []string {
		t.Helper()
		got, err := db.TaskAddedPaths(ctx, repo, task, most)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := read("acme/app", "#7", 10); len(got) != 0 {
		t.Fatalf("files read before any was saved: %v", got)
	}
	evs := []events.Event{
		{At: t0, Repo: "acme/app", Kind: events.ClaimGranted, Agent: "b1", Task: "#7", Paths: events.ClaimPaths([]string{"a.go"})},
		{At: t0.Add(time.Minute), Repo: "Acme/App", Kind: events.ClaimPathsAdded, Agent: "b1", Task: "#7", Paths: events.ClaimPaths([]string{"b.go", "c.go"})},
		{At: t0.Add(2 * time.Minute), Repo: "acme/app", Kind: events.ClaimPathsAdded, Agent: "b1", Task: "#7"},
		{At: t0.Add(3 * time.Minute), Repo: "acme/app", Kind: events.ClaimPathsAdded, Agent: "b2", Task: "#7", Paths: events.ClaimPaths([]string{"c.go", "d/**"})},
		{At: t0, Repo: "acme/other", Kind: events.ClaimPathsAdded, Agent: "b3", Task: "#7", Paths: events.ClaimPaths([]string{"z.go"})},
		{At: t0, Repo: "acme/app", Kind: events.ClaimPathsAdded, Agent: "b4", Task: "#70", Paths: events.ClaimPaths([]string{"y.go"})},
		{At: t0, Repo: "acme/app", Kind: events.ClaimPathsAdded, Agent: "b5", Task: "Fix-Login", Paths: events.ClaimPaths([]string{"x.go"})},
	}
	if err := db.AddEvents(ctx, evs, t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := read("ACME/app", "#7", 10); !slices.Equal(got, []string{"b.go", "c.go", "d/**"}) {
		t.Fatalf("added to #7: %v", got)
	}
	if got := read("acme/app", "#7", 1); !slices.Equal(got, []string{"b.go", "c.go"}) {
		t.Fatalf("added to #7, one event read: %v", got)
	}
	for _, c := range []struct{ repo, task string }{{"acme/app", "fix-login"}, {"acme/app", ""}, {"acme/app", "#8"}, {"", "#7"}} {
		if got := read(c.repo, c.task, 10); len(got) != 0 {
			t.Fatalf("%q %q read %v", c.repo, c.task, got)
		}
	}
}
