package store

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/settings"
	"github.com/mergepace/mergepace/internal/usage"
)

// BudgetForecasts reads, for pages, each budget's state with what is set
// aside, how many runs hold it and where it is heading: an organization's
// weekly budget used at 100 an hour runs out before its reset; a
// repository's budget with no pace to go on has no forecast; an agent that
// polls counts as a run only in its repository's budget.
func TestBudgetForecasts(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC) // a Wednesday
	weekly := orgBudget(10000)
	weekly.Budget.Budget = settings.Budget{Amount: 10000, Window: settings.WindowFixed, Every: settings.EveryWeek, Day: "sun", At: "18:00"}
	chain := ReserveChain{Repo: "acme/app", Budgets: []ReserveBudget{repoBudget(1000), weekly}, Now: now}
	if _, err := db.AddStartReserved(ctx, reservedStart("s-a1", now), chain, ReserveItem{Kind: usage.ReserveTask, HighEnd: 300}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.pool.Exec(ctx, `INSERT INTO usage_reservations (repo, start_id, claim_id, kind, tier, high_end, created)
		VALUES ('acme/app', '', 'c-1', 'task', '', 100, $1)`, now); err != nil {
		t.Fatal(err)
	}
	for h := 1; h <= 24; h++ {
		if _, err := db.pool.Exec(ctx, `INSERT INTO usage_buckets (level_kind, level_key, tier, bucket, reported) VALUES ('org', 'github.com:1', '', $1, 100)`,
			now.Add(-time.Duration(h)*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	got, err := db.BudgetForecasts(ctx, chain)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("%d forecasts, want 2", len(got))
	}
	repo, org := got[0], got[1]
	if repo.State.Counted != 400 || repo.SetAside != 400 || repo.Runs != 2 || repo.Forecast.Runs() {
		t.Errorf("the repository's: %+v; want 400 set aside for 2 runs, no forecast", repo)
	}
	// 2,400 used and 300 set aside of 10,000: 73 hours left at 100 an hour,
	// before the reset on Sunday 18:00.
	if want := now.Add(73 * time.Hour); org.State.Counted != 2700 || org.SetAside != 300 || org.Runs != 1 || !org.Forecast.RunsOut.Equal(want) {
		t.Errorf("the organization's: counted %d, set aside %d, %d runs, runs out %v; want 2700, 300, 1, %v",
			org.State.Counted, org.SetAside, org.Runs, org.Forecast.RunsOut, want)
	}
	if _, err := db.BudgetForecasts(ctx, ReserveChain{}); err == nil {
		t.Error("a chain with no repository was read")
	}
}
