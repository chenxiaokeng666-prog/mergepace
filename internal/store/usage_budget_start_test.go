package store

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/usage"
)

// reservedStart is a pending start of acme/app for AddStartReserved.
func reservedStart(id string, at time.Time) launcher.Start {
	return launcher.Start{ID: id, Repo: "acme/app", LauncherID: "l-1", Role: launcher.RoleBuilder, Rule: "new_work", At: at, Result: launcher.ResultPending}
}

func startCount(t *testing.T, db *DB) int {
	t.Helper()
	var n int
	if err := db.pool.QueryRow(context.Background(), `SELECT count(*) FROM launcher_starts`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Two runners (two server copies) start work at once against one budget
// that has room for one: one start is recorded and reserved, the other is
// held and recorded nowhere.
func TestAddStartReservedTwoRunnersStartOnce(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC)
	chain := ReserveChain{Repo: "acme/app", Budgets: []ReserveBudget{repoBudget(100)}, Now: now}
	type answer struct {
		r   Reserved
		err error
	}
	answers := make(chan answer, 2)
	var wg sync.WaitGroup
	for _, id := range []string{"s-a1", "s-a2"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := db.AddStartReserved(ctx, reservedStart(id, now), chain, ReserveItem{Kind: usage.ReserveTask, Tier: "standard", HighEnd: 60, Task: "#7"})
			answers <- answer{r, err}
		}()
	}
	wg.Wait()
	close(answers)
	var started, held int
	for a := range answers {
		if a.err != nil {
			t.Fatal(a.err)
		}
		if a.r.Held {
			held++
			if a.r.Hold.Why != usage.WhyUsageBudget {
				t.Errorf("held for %q, want usage_budget", a.r.Hold.Why)
			}
		} else {
			started++
		}
	}
	if started != 1 || held != 1 {
		t.Fatalf("%d started and %d held, want 1 and 1", started, held)
	}
	if n := startCount(t, db); n != 1 {
		t.Errorf("%d starts recorded, want 1: a held start must not be recorded", n)
	}
	if got := openSum(t, db); got != 60 {
		t.Errorf("open reservations %v, want 60", got)
	}
}

func TestAddStartReservedIDTakenWritesNothing(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC)
	chain := ReserveChain{Repo: "acme/app", Budgets: []ReserveBudget{repoBudget(1000)}, Now: now}
	item := ReserveItem{Kind: usage.ReserveTask, HighEnd: 60}
	if _, err := db.AddStartReserved(ctx, reservedStart("s-a1", now), chain, item); err != nil {
		t.Fatal(err)
	}
	if _, err := db.AddStartReserved(ctx, reservedStart("s-a1", now), chain, item); !errors.Is(err, ErrStartIDTaken) {
		t.Fatalf("a start ID used twice: %v, want ErrStartIDTaken", err)
	}
	if got := openSum(t, db); got != 60 {
		t.Errorf("open reservations %v, want only the first's 60", got)
	}
}
