package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/usage"
)

func TestRunUsedReadsReportsAndReservations(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	at := time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC)
	addStart(t, db, "s-a1", "", "reviewer", "")
	reserve(t, db, "s-a1", 100, at.Add(-time.Hour))
	reserve(t, db, "s-a1", 50, at.Add(-time.Minute))
	reserve(t, db, "s-b2", 900, at.Add(-time.Hour)) // another run
	c := &BudgetCount{}
	addCounted(t, db, budgetReport("r1", "s-a1", "snapshot", 40), at, c)
	addCounted(t, db, budgetReport("r2", "s-a1", "snapshot", 70), at.Add(time.Minute), c)
	addCounted(t, db, budgetReport("r3", "s-b2", "snapshot", 500), at, c)

	got, err := db.RunUsed(ctx, "Acme/App", "s-a1", c)
	if err != nil {
		t.Fatal(err)
	}
	// Each snapshot is the run's total so far: the largest counts.
	if got.Used != 70 || got.Reserved != 150 || got.Role != "reviewer" {
		t.Errorf("RunUsed = %+v, want used 70, reserved 150, role reviewer", got)
	}
	none, err := db.RunUsed(ctx, "acme/app", "s-c3", c)
	if err != nil || none.Used != 0 || none.Reserved != 0 || none.Role != "" {
		t.Errorf("a run with nothing: %+v, %v", none, err)
	}
	if _, err := db.RunUsed(ctx, "acme/app", " ", c); err == nil {
		t.Error("a run with no start ID must be refused")
	}
}

func TestReserveRunOncePerPullRequest(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC)
	addStart(t, db, "s-r1", "", "reviewer", "")
	chain := ReserveChain{Repo: "acme/app", Budgets: []ReserveBudget{repoBudget(1000)}, Now: now}
	// The start reserved a review of #7 when it was started.
	reserveIn(t, db, chain, ReserveItem{StartID: "s-r1", Kind: usage.ReserveReview, PR: 7, HighEnd: 100, Finishing: true})

	review := func(pr int, high int64) Reserved {
		t.Helper()
		r, err := db.ReserveRun(ctx, chain, ReserveItem{StartID: "s-r1", Kind: usage.ReserveReview, PR: pr, HighEnd: high, Finishing: true})
		if err != nil {
			t.Fatalf("ReserveRun #%d: %v", pr, err)
		}
		return r
	}
	// #7 was reserved by the start: nothing more.
	if r := review(7, 100); r.Held || len(r.IDs) != 0 {
		t.Errorf("#7 again: %+v", r)
	}
	// #8 reserves once, asking again adds nothing.
	if r := review(8, 100); r.Held || len(r.IDs) != 1 {
		t.Errorf("#8: %+v", r)
	}
	if r := review(8, 100); r.Held || len(r.IDs) != 0 {
		t.Errorf("#8 again: %+v", r)
	}
	if got := openSum(t, db); got != 200 {
		t.Errorf("open %v, want 200", got)
	}
	// One that doesn't fit is held and writes nothing.
	if r := review(9, 900); !r.Held || r.Hold.Why != usage.WhyUsageBudget {
		t.Errorf("#9 over the budget: %+v", r)
	}
	if got := openSum(t, db); got != 200 {
		t.Errorf("open %v after a hold, want 200", got)
	}
}

func TestReserveRunRefusesRunsNotInFlight(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC)
	chain := ReserveChain{Repo: "acme/app", Budgets: []ReserveBudget{repoBudget(1000)}, Now: now}
	item := ReserveItem{Kind: usage.ReserveReview, PR: 7, HighEnd: 100, Finishing: true}
	// No start ID, a start not recorded, and one whose run ended.
	addStart(t, db, "s-d0e1", "", "reviewer", "")
	addCounted(t, db, budgetReport("f", "s-d0e1", "final", 10), now, &BudgetCount{})
	for _, start := range []string{"", "s-0ff1", "s-d0e1"} {
		it := item
		it.StartID = start
		if _, err := db.ReserveRun(ctx, chain, it); !errors.Is(err, ErrRunNotInFlight) {
			t.Errorf("start %q: %v, want ErrRunNotInFlight", start, err)
		}
	}
	if got := openSum(t, db); got != 0 {
		t.Errorf("open %v, want nothing reserved", got)
	}
}

// TestRunUsedAfterRename: what a run reserved before its repository's
// rename still counts in its "twice what it reserved" limit read under the
// new name (#2958), and another run's reservation doesn't.
func TestRunUsedAfterRename(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	at := time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC)
	addRepo(t, db, "acme/app", "7")
	addStart(t, db, "s-f1", "l-1", "builder", "strong")
	chain := func(name string) ReserveChain {
		return ReserveChain{Repo: name, Budgets: []ReserveBudget{repoBudgetOf("7", 10000)}, Now: at}
	}
	for _, it := range []ReserveItem{
		{StartID: "s-f1", Kind: usage.ReserveTask, Tier: "strong", HighEnd: 600},
		{StartID: "s-g2", Kind: usage.ReserveTask, Tier: "strong", HighEnd: 900},
	} {
		if r := reserveIn(t, db, chain("acme/app"), it); r.Held {
			t.Fatalf("held: %+v", r.Hold)
		}
	}
	if _, err := db.RenameRepo(ctx, "github.com", "7", "acme/web"); err != nil {
		t.Fatal(err)
	}
	got, err := db.RunUsed(ctx, "acme/web", "s-f1", &BudgetCount{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Reserved != 600 || got.Role != "builder" {
		t.Errorf("RunUsed after the rename = %+v, want reserved 600 (made under the earlier name), role builder", got)
	}
}
