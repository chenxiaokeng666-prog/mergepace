package store

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/usage"
)

func TestSetStartOutcomeReleasesRefusedFire(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	at := time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		start  string
		result launcher.Result
		state  string // a waiting worker's start already sent keeps its outcome
		open   bool
	}{
		{"s-0a1", launcher.ResultLimited, "", false},
		{"s-0a2", launcher.ResultFailed, "", false},
		{"s-0a3", launcher.ResultPending, "", true},
		{"s-0a4", launcher.ResultSent, "", true},
		{"s-0a5", launcher.ResultFailed, "sent", true},
	} {
		addStart(t, db, c.start, "l-1", "builder", "")
		if c.state != "" {
			if _, err := db.pool.Exec(ctx, `UPDATE launcher_starts SET state = $2 WHERE id = $1`, c.start, c.state); err != nil {
				t.Fatal(err)
			}
		}
		setup := reserveKind(t, db, c.start, usage.ReserveSetup, 40, at, "")
		task := reserveKind(t, db, c.start, usage.ReserveTask, 100, at, "")
		if _, err := db.SetStartOutcome(ctx, "Acme/App", c.start, c.result, "", ""); err != nil {
			t.Fatal(err)
		}
		for _, id := range []int64{setup, task} {
			r := reservation(t, db, id)
			if r.open != c.open {
				t.Errorf("%s answered %s (state %q): reservation open = %v, want %v", c.start, c.result, c.state, r.open, c.open)
			}
			if !r.open && r.why != usage.ReleasedRefused {
				t.Errorf("%s: released as %q, want %q", c.start, r.why, usage.ReleasedRefused)
			}
		}
		if _, ok := assumedFor(t, db, c.start); ok {
			t.Errorf("%s: a refused fire got an assumed row", c.start)
		}
	}
	// Another run's reservations are left alone.
	other := reserveKind(t, db, "s-0b1", usage.ReserveTask, 50, at, "")
	addStart(t, db, "s-0b2", "l-1", "builder", "")
	if _, err := db.SetStartOutcome(ctx, "acme/app", "s-0b2", launcher.ResultFailed, "", ""); err != nil {
		t.Fatal(err)
	}
	if !reservation(t, db, other).open {
		t.Error("a refused fire released another run's reservation")
	}
}

func TestEndRunsLostFinalThenLateReport(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	at := time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC)
	c := orgAndRepo()
	c.RunLimits = map[string]int64{"builder": 60}
	addLauncher(t, db, "l-strong", "strong")
	addStart(t, db, "s-1f", "l-strong", "builder", "")
	setup := reserveKind(t, db, "s-1f", usage.ReserveSetup, 40, at, "")
	task := reserveKind(t, db, "s-1f", usage.ReserveTask, 100, at, "")
	// A takeover moved most of an older reservation away: it counts at its
	// shrunk high end, as stored.
	reserveKind(t, db, "s-1f", usage.ReserveTask, 20, at, usage.ReleasedTakeover)
	addCounted(t, db, budgetReport("q1", "s-1f", "snapshot", 30), at.Add(10*time.Minute), c)

	end := at.Add(4 * time.Hour)
	n, err := db.EndRuns(ctx, "acme/app", []RunEnd{{StartID: "s-1f"}}, c, end)
	if err != nil || n != 1 {
		t.Fatalf("EndRuns = %d, %v; want 1 run ended", n, err)
	}
	// 40 + 100 + 20 reserved, 30 reported: 130 assumed; the organization's
	// share stops at the run's cap of 60 (30 already reported there).
	if got, ok := assumedFor(t, db, "s-1f"); !ok || got != 130 {
		t.Errorf("assumed = %v (%v), want 130", got, ok)
	}
	if rep, as := bucketSum(t, db, BudgetRepo, "acme/app"); rep != 30 || as != 130 {
		t.Errorf("repository: reported %v, assumed %v (want 30, 130)", rep, as)
	}
	if rep, as := bucketSum(t, db, BudgetOrg, "github.com:1"); rep != 30 || as != 30 {
		t.Errorf("organization: reported %v, assumed %v (want 30, 30)", rep, as)
	}
	for _, id := range []int64{setup, task} {
		if r := reservation(t, db, id); r.open || r.why != usage.ReleasedAssumed {
			t.Errorf("reservation %d: open %v, why %q; want released as assumed", id, r.open, r.why)
		}
	}
	// Again: one row per run, nothing counted twice.
	if n, err := db.EndRuns(ctx, "acme/app", []RunEnd{{StartID: "s-1f"}}, c, end.Add(15*time.Minute)); err != nil || n != 0 {
		t.Errorf("EndRuns again = %d, %v; want nothing", n, err)
	}
	if _, as := bucketSum(t, db, BudgetRepo, "acme/app"); as != 130 {
		t.Errorf("assumed again: %v", as)
	}
	// The late final report takes out exactly what was put in.
	addCounted(t, db, budgetReport("q2", "s-1f", "final", 150), end.Add(30*time.Minute), c)
	if _, ok := assumedFor(t, db, "s-1f"); ok {
		t.Error("the assumed row outlived the late report")
	}
	if rep, as := bucketSum(t, db, BudgetRepo, "acme/app"); rep != 150 || as != 0 {
		t.Errorf("repository after the late report: reported %v, assumed %v (want 150, 0)", rep, as)
	}
	if rep, as := bucketSum(t, db, BudgetOrg, "github.com:1"); rep != 60 || as != 0 {
		t.Errorf("organization after the late report: reported %v, assumed %v (want 60, 0)", rep, as)
	}
	// Ended once it reported: listed again, it gets no new row.
	if n, err := db.EndRuns(ctx, "acme/app", []RunEnd{{StartID: "s-1f"}}, c, end.Add(time.Hour)); err != nil || n != 0 {
		t.Errorf("EndRuns after the final report = %d, %v; want nothing", n, err)
	}
	if _, ok := assumedFor(t, db, "s-1f"); ok {
		t.Error("a run with a final report got an assumed row")
	}
}

func TestEndRunsIgnoredFinal(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	at := time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC)
	c := orgAndRepo()
	addStart(t, db, "s-2f", "l-1", "builder", "")
	held := reserveKind(t, db, "s-2f", usage.ReserveTask, 200, at, "")
	final := addCounted(t, db, budgetReport("w1", "s-2f", "final", 120), at.Add(time.Hour), c)
	if r := reservation(t, db, held); r.open || r.why != usage.ReleasedFinal {
		t.Fatalf("the final report didn't release the reservation: %+v", r)
	}
	if _, err := db.IgnoreUsageReport(ctx, "acme/app", final, "octo", at.Add(2*time.Hour), c); err != nil {
		t.Fatal(err)
	}
	if rep, _ := bucketSum(t, db, BudgetRepo, "acme/app"); rep != 0 {
		t.Fatalf("the ignored report still counts %v", rep)
	}
	// Its run has neither a final report that counts nor an assumed row:
	// its high ends are assumed, in every level.
	n, err := db.EndRuns(ctx, "acme/app", []RunEnd{{StartID: "s-2f"}}, c, at.Add(5*time.Hour))
	if err != nil || n != 1 {
		t.Fatalf("EndRuns = %d, %v; want 1", n, err)
	}
	if got, ok := assumedFor(t, db, "s-2f"); !ok || got != 200 {
		t.Errorf("assumed = %v (%v), want 200", got, ok)
	}
	for _, l := range [][2]string{{BudgetRepo, "acme/app"}, {BudgetOrg, "github.com:1"}} {
		if rep, as := bucketSum(t, db, l[0], l[1]); rep != 0 || as != 200 {
			t.Errorf("%s: reported %v, assumed %v (want 0, 200)", l[0], rep, as)
		}
	}
}

func TestEndRunsNeverCalledAndBackstop(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	c := &BudgetCount{Levels: []BudgetLevel{{Kind: BudgetRepo, Key: "acme/app"}}}
	// Marked not working: only its setup reservation is assumed.
	silentSetup := reserveKind(t, db, "s-3a", usage.ReserveSetup, 40, now.Add(-11*time.Minute), "")
	silentTask := reserveKind(t, db, "s-3a", usage.ReserveTask, 100, now.Add(-11*time.Minute), "")
	// Not listed, but holding a reservation StaleRun after its newest: the
	// backstop ends it. A younger one not listed stays.
	stale := reserveKind(t, db, "s-3b", usage.ReserveTask, 70, now.Add(-StaleRun-time.Minute), "")
	young := reserveKind(t, db, "s-3c", usage.ReserveTask, 90, now.Add(-time.Hour), "")
	// A run that made no reservation gets no row.
	n, err := db.EndRuns(ctx, "acme/app", []RunEnd{{StartID: "s-3a", NeverCalled: true}, {StartID: "s-3d"}}, c, now)
	if err != nil || n != 2 {
		t.Fatalf("EndRuns = %d, %v; want 2", n, err)
	}
	if got, ok := assumedFor(t, db, "s-3a"); !ok || got != 40 {
		t.Errorf("never called in: assumed %v (%v), want its setup reservation, 40", got, ok)
	}
	if got, ok := assumedFor(t, db, "s-3b"); !ok || got != 70 {
		t.Errorf("backstop: assumed %v (%v), want 70", got, ok)
	}
	for _, id := range []int64{silentSetup, silentTask, stale} {
		if r := reservation(t, db, id); r.open || r.why != usage.ReleasedAssumed {
			t.Errorf("reservation %d: %+v; want released as assumed", id, r)
		}
	}
	if !reservation(t, db, young).open {
		t.Error("a run not listed and not stale was ended")
	}
	for _, s := range []string{"s-3c", "s-3d"} {
		if _, ok := assumedFor(t, db, s); ok {
			t.Errorf("%s got an assumed row", s)
		}
	}
	if _, as := bucketSum(t, db, BudgetRepo, "acme/app"); as != 110 {
		t.Errorf("repository assumed %v, want 110", as)
	}
	if _, err := db.EndRuns(ctx, "acme/app", nil, nil, now); err == nil {
		t.Error("EndRuns without how reports count wasn't refused")
	}
}
