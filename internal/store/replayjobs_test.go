package store

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// The shared Report read (#3062): one row per repository and period. A
// running read keeps its place against another claim until its heartbeat
// is old; a finished one gives way to a read decided from it, never to one
// decided from an older read. Only the claiming read writes it, and the
// report is left out of a read that already has it.
func TestReplayJobs(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	if _, found, err := db.ReplayJob(ctx, "acme/app", 14, "", 0); err != nil || found {
		t.Fatalf("nothing shared yet: %v %v", found, err)
	}
	a := ReplayJob{ID: "a", Repo: "Acme/App", Days: 14, Started: t0, Progress: "Starting", Heartbeat: t0}
	if ok, err := db.ClaimReplayJob(ctx, a, t0, t0.Add(-2*time.Minute)); err != nil || !ok {
		t.Fatalf("first claim: %v %v", ok, err)
	}
	// Another copy, a moment later, while a runs: refused.
	b := ReplayJob{ID: "b", Repo: "acme/app", Days: 14, Started: t0.Add(time.Second), Heartbeat: t0.Add(time.Second)}
	if ok, err := db.ClaimReplayJob(ctx, b, b.Started, b.Started.Add(-2*time.Minute)); err != nil || ok {
		t.Fatalf("claimed over a running read: %v %v", ok, err)
	}
	// Another period is its own row.
	if ok, _ := db.ClaimReplayJob(ctx, ReplayJob{ID: "c", Repo: "acme/app", Days: 30, Started: t0, Heartbeat: t0}, t0, t0); !ok {
		t.Fatal("another period refused")
	}
	// Only the claiming read writes.
	if _, ours, err := db.UpdateReplayJob(ctx, ReplayJob{ID: "b", Repo: "acme/app", Days: 14, Progress: "x", Heartbeat: t0}); err != nil || ours {
		t.Fatalf("another read wrote: %v %v", ours, err)
	}
	rep := json.RawMessage(`{"pulls_merged": 3}`)
	a.Progress, a.Running, a.Done, a.Report, a.Heartbeat, a.Ended = "Done", true, true, rep, t0.Add(time.Minute), t0.Add(time.Minute)
	if rev, ours, err := db.UpdateReplayJob(ctx, a); err != nil || !ours || rev != 1 {
		t.Fatalf("write: %d %v %v", rev, ours, err)
	}
	got, found, err := db.ReplayJob(ctx, "ACME/app", 14, "", 0)
	if err != nil || !found || got.ID != "a" || !got.Running || !got.Done || got.Progress != "Done" || got.Rev != 1 ||
		!got.Ended.Equal(a.Ended) || !got.Heartbeat.Equal(a.Heartbeat) || !got.Started.Equal(t0) || got.Repo != "Acme/App" {
		t.Fatalf("read: %+v %v %v", got, found, err)
	}
	var m map[string]int
	if err := json.Unmarshal(got.Report, &m); err != nil || m["pulls_merged"] != 3 {
		t.Fatalf("report: %s %v", got.Report, err)
	}
	if again, _, _ := db.ReplayJob(ctx, "acme/app", 14, "a", got.Rev); again.Report != nil {
		t.Fatalf("report read again: %s", again.Report)
	}
	// A heartbeat alone keeps the report and its rev.
	a.Report, a.Heartbeat = nil, t0.Add(2*time.Minute)
	if rev, ours, _ := db.UpdateReplayJob(ctx, a); !ours || rev != 1 {
		t.Fatal("heartbeat refused")
	}
	if got, _, _ := db.ReplayJob(ctx, "acme/app", 14, "", 0); got.Rev != 1 || got.Report == nil {
		t.Fatalf("heartbeat changed the report: %+v", got)
	}
	// A copy that stopped: its heartbeat is old, so another takes over.
	d := ReplayJob{ID: "d", Repo: "acme/app", Days: 14, Started: t0.Add(10 * time.Minute), Heartbeat: t0.Add(10 * time.Minute)}
	if ok, _ := db.ClaimReplayJob(ctx, d, t0, t0.Add(time.Minute)); ok {
		t.Fatal("took over a read with a fresh heartbeat")
	}
	if ok, err := db.ClaimReplayJob(ctx, d, t0, t0.Add(8*time.Minute)); err != nil || !ok {
		t.Fatalf("take over: %v %v", ok, err)
	}
	if _, ours, _ := db.UpdateReplayJob(ctx, a); ours {
		t.Fatal("the stopped read still writes")
	}
	got, _, _ = db.ReplayJob(ctx, "acme/app", 14, "a", 1)
	if got.ID != "d" || got.Done || got.Report != nil || got.Rev != 2 {
		t.Fatalf("taken over: %+v", got)
	}
	// Finished: a read decided from an older one is refused, one decided
	// from it takes its place.
	d.Running, d.Done, d.Heartbeat = false, true, t0.Add(11*time.Minute)
	if _, ours, _ := db.UpdateReplayJob(ctx, d); !ours {
		t.Fatal("finish refused")
	}
	e := ReplayJob{ID: "e", Repo: "acme/app", Days: 14, Started: t0.Add(time.Hour), Heartbeat: t0.Add(time.Hour)}
	if ok, _ := db.ClaimReplayJob(ctx, e, t0, e.Started); ok {
		t.Fatal("a read decided from an older one took the place of a newer one")
	}
	if ok, _ := db.ClaimReplayJob(ctx, e, d.Started, e.Started); !ok {
		t.Fatal("a refresh of the finished read refused")
	}
	if _, err := db.ClaimReplayJob(ctx, ReplayJob{}, t0, t0); err == nil {
		t.Fatal("an empty job was claimed")
	}
	// Old rows go, the others stay.
	n, err := db.DeleteOldReplayJobs(ctx, t0.Add(30*time.Minute))
	if err != nil || n != 1 {
		t.Fatalf("deleted %d: %v", n, err)
	}
	if _, found, _ := db.ReplayJob(ctx, "acme/app", 30, "", 0); found {
		t.Fatal("old row kept")
	}
	if _, found, _ := db.ReplayJob(ctx, "acme/app", 14, "", 0); !found {
		t.Fatal("recent row deleted")
	}
}
