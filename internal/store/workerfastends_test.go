package store

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/usage"
)

// A worker key is returned when its last two confirmed starts both ended
// "ended_fast" (#6509); a newer start that didn't, only one fast end, an
// ignored report or a start before since keeps it out.
func TestFastEndedWorkerKeys(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	n := 0
	sent := func(repo, key string, when time.Time) string {
		t.Helper()
		n++
		id := fmt.Sprintf("s-%08x", n)
		if err := db.AddStart(ctx, launcher.Start{ID: id, Repo: repo, LauncherID: "w-1", Role: "builder", Reason: "free task", At: when, Result: launcher.ResultPending}); err != nil {
			t.Fatal(err)
		}
		db.OfferStart(ctx, repo, id, "standard", when)
		db.AnswerStart(ctx, repo, id, key, when)
		if _, ok, err := db.AckStart(ctx, id, key, "", "", when); !ok || err != nil {
			t.Fatalf("ack %s: %v %v", id, ok, err)
		}
		return id
	}
	report := func(repo, start, end string, received time.Time) int64 {
		t.Helper()
		n++
		r := usage.Report{Repo: repo, ReportID: fmt.Sprintf("r-%s-%d", start, n), StartID: start, Kind: "final", End: end, Tokens: usage.Tokens{Read: num(1)}}
		id, _, err := db.AddUsageReport(ctx, r, UsageMeta{ReceivedAt: received})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	// fast: two runs in a row ended at once.
	report("acme/app", sent("acme/app", "fast", at), usage.EndEndedFast, at.Add(time.Minute))
	report("acme/app", sent("acme/app", "fast", at.Add(10*time.Minute)), usage.EndEndedFast, at.Add(11*time.Minute))
	// one: only one fast end.
	report("acme/app", sent("acme/app", "one", at), "done", at.Add(time.Minute))
	report("acme/app", sent("acme/app", "one", at.Add(10*time.Minute)), usage.EndEndedFast, at.Add(11*time.Minute))
	// worked: two fast ends, then a run that worked: the hold lifts.
	report("acme/app", sent("acme/app", "worked", at), usage.EndEndedFast, at.Add(time.Minute))
	report("acme/app", sent("acme/app", "worked", at.Add(10*time.Minute)), usage.EndEndedFast, at.Add(11*time.Minute))
	report("acme/app", sent("acme/app", "worked", at.Add(20*time.Minute)), "done", at.Add(21*time.Minute))
	// running: two fast ends, then a start with no report yet.
	report("acme/app", sent("acme/app", "running", at), usage.EndEndedFast, at.Add(time.Minute))
	report("acme/app", sent("acme/app", "running", at.Add(10*time.Minute)), usage.EndEndedFast, at.Add(11*time.Minute))
	sent("acme/app", "running", at.Add(20*time.Minute))
	// ignored: one of its two reports was ignored.
	report("acme/app", sent("acme/app", "ignored", at), usage.EndEndedFast, at.Add(time.Minute))
	bad := report("acme/app", sent("acme/app", "ignored", at.Add(10*time.Minute)), usage.EndEndedFast, at.Add(11*time.Minute))
	if _, err := db.IgnoreUsageReport(ctx, "acme/app", bad, "octo", at, nil); err != nil {
		t.Fatal(err)
	}
	// old: both before since.
	report("acme/app", sent("acme/app", "old", at.Add(-48*time.Hour)), usage.EndEndedFast, at.Add(-47*time.Hour))
	report("acme/app", sent("acme/app", "old", at.Add(-47*time.Hour)), usage.EndEndedFast, at.Add(-46*time.Hour))

	got, err := db.FastEndedWorkerKeys(ctx, at.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !got["fast"].Equal(at.Add(11*time.Minute)) {
		t.Fatalf("keys %v, want only fast, held from its newer report", got)
	}
}
