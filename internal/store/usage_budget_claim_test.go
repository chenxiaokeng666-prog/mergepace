package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mergepace/mergepace/internal/lease"
	"github.com/mergepace/mergepace/internal/usage"
)

// claimIn grants claim id on task to agent in acme/app through the claims'
// backend, reserving high for it in the same transaction (start: the run's
// start ID, "" for an agent that polls). held says the reservation didn't
// fit: the change is refused and nothing is saved.
func claimIn(t *testing.T, db *DB, chain ReserveChain, id, task, start string, high int64, expires time.Time) (held bool, err error) {
	t.Helper()
	errHeld := errors.New("held")
	l := lease.Lease{ID: id, Repo: "acme/app", Agent: "octo/builder", Task: task, Granted: chain.Now, Expires: expires}
	err = db.Claims().Change(context.Background(), "acme/app", func([]lease.Lease) (lease.Changes, error) {
		return lease.Changes{Put: []lease.Lease{l}, Within: func(ctx context.Context, tx any) error {
			r, err := ReserveClaimTx(ctx, tx, chain, []ReserveItem{{StartID: start, ClaimID: id, Task: task, Kind: usage.ReserveTask, HighEnd: high}})
			if err != nil {
				return err
			}
			if r.Held {
				return errHeld
			}
			return nil
		}}, nil
	})
	if errors.Is(err, errHeld) {
		return true, nil
	}
	return false, err
}

// claimReservation is the open or ended reservation of claim, with its
// start ID; ok is false when there is none.
func claimReservation(t *testing.T, db *DB, claim string) (r reservationRow, start string, ok bool) {
	t.Helper()
	var at *time.Time
	err := db.pool.QueryRow(context.Background(), `SELECT used, released_why, released_at, start_id FROM usage_reservations
		WHERE claim_id = $1 ORDER BY id DESC LIMIT 1`, claim).Scan(&r.used, &r.why, &at, &start)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, "", false
	}
	if err != nil {
		t.Fatal(err)
	}
	r.open = at == nil
	return r, start, true
}

func leaseSaved(t *testing.T, db *DB, id string) bool {
	t.Helper()
	_, ok, err := db.Claims().Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func TestClaimReservesInItsTransaction(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC)
	chain := ReserveChain{Repo: "acme/app", Budgets: []ReserveBudget{repoBudget(100)}, Now: now}
	later := now.Add(time.Hour)

	// A hand-out that fits: the claim and its reservation are saved
	// together.
	if held, err := claimIn(t, db, chain, "c-1", "#5", "", 60, later); err != nil || held {
		t.Fatalf("first hand-out: held %v, %v", held, err)
	}
	if !leaseSaved(t, db, "c-1") {
		t.Fatal("the claim wasn't saved")
	}
	if r, _, ok := claimReservation(t, db, "c-1"); !ok || !r.open {
		t.Fatalf("the claim's reservation: %+v, %v; want open", r, ok)
	}
	// A second that doesn't fit (60 more, 85 for new work): neither the
	// claim nor a reservation is saved.
	if held, err := claimIn(t, db, chain, "c-2", "#6", "", 60, later); err != nil || !held {
		t.Fatalf("second hand-out: held %v, %v; want held", held, err)
	}
	if leaseSaved(t, db, "c-2") {
		t.Error("a claim whose reservation didn't fit was saved")
	}
	if _, _, ok := claimReservation(t, db, "c-2"); ok {
		t.Error("a held hand-out wrote a reservation")
	}
	// A reservation that fails (here: a kind that isn't known) undoes the
	// claim too.
	l := lease.Lease{ID: "c-3", Repo: "acme/app", Agent: "octo/builder", Task: "#7", Granted: now, Expires: later}
	err := db.Claims().Change(ctx, "acme/app", func([]lease.Lease) (lease.Changes, error) {
		return lease.Changes{Put: []lease.Lease{l}, Within: func(ctx context.Context, tx any) error {
			_, err := ReserveClaimTx(ctx, tx, chain, []ReserveItem{{ClaimID: "c-3", Task: "#7", Kind: "lunch", HighEnd: 1}})
			return err
		}}, nil
	})
	if err == nil || leaseSaved(t, db, "c-3") {
		t.Errorf("a failed reservation: %v, claim saved %v; want an error and no claim", err, leaseSaved(t, db, "c-3"))
	}
	// Anything but the claims' own transaction is refused.
	if _, err := ReserveClaimTx(ctx, "not a tx", chain, []ReserveItem{{ClaimID: "c-4", Kind: usage.ReserveTask}}); err == nil {
		t.Error("ReserveClaimTx took something that isn't a transaction")
	}

	// The claim given back ends its reservation in the same change.
	if err := db.Claims().Change(ctx, "acme/app", func([]lease.Lease) (lease.Changes, error) {
		return lease.Changes{Delete: []string{"c-1"}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if r, _, _ := claimReservation(t, db, "c-1"); r.open || r.why != usage.ReleasedClaimEnd {
		t.Errorf("after the claim ended: %+v; want ended as claim_end", r)
	}
	// Room again for the second hand-out.
	if held, err := claimIn(t, db, chain, "c-2", "#6", "", 60, later); err != nil || held {
		t.Fatalf("hand-out after the claim ended: held %v, %v", held, err)
	}
}

func TestClaimReservationRunsAndExpiry(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC)
	chain := ReserveChain{Repo: "acme/app", Budgets: []ReserveBudget{repoBudget(1000)}, Now: now}
	addLauncher(t, db, "l-1", "standard")
	addStart(t, db, "s-7f3c01", "l-1", "builder", "")

	// A run in flight keeps its start ID; its reservation doesn't end with
	// its claim (it ends with the run).
	if held, err := claimIn(t, db, chain, "c-run", "#5", "s-7f3c01", 100, now.Add(time.Hour)); err != nil || held {
		t.Fatalf("run's hand-out: %v, %v", held, err)
	}
	if _, start, _ := claimReservation(t, db, "c-run"); start != "s-7f3c01" {
		t.Errorf("the run's reservation has start %q, want s-7f3c01", start)
	}
	// A start ID that isn't a start of this repository counts as an agent
	// that polls: its reservation ends with its claim, so a name can't make
	// one nothing ever ends.
	if held, err := claimIn(t, db, chain, "c-ghost", "#6", "s-0bad1d", 100, now.Add(time.Minute)); err != nil || held {
		t.Fatalf("made-up start's hand-out: %v, %v", held, err)
	}
	if _, start, _ := claimReservation(t, db, "c-ghost"); start != "" {
		t.Errorf("a start that doesn't exist kept start ID %q", start)
	}
	// So does a run that already sent its final report.
	addCounted(t, db, budgetReport("f-1", "s-7f3c01", "final", 10), now, &BudgetCount{})
	if held, err := claimIn(t, db, chain, "c-after", "#7", "s-7f3c01", 50, now.Add(time.Minute)); err != nil || held {
		t.Fatalf("hand-out after the final report: %v, %v", held, err)
	}
	if _, start, _ := claimReservation(t, db, "c-after"); start != "" {
		t.Errorf("a run that ended kept start ID %q", start)
	}

	if err := db.Claims().Change(ctx, "acme/app", func([]lease.Lease) (lease.Changes, error) {
		return lease.Changes{Delete: []string{"c-run"}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if r, _, _ := claimReservation(t, db, "c-run"); r.why == usage.ReleasedClaimEnd {
		t.Error("a run's reservation ended with its claim")
	}
	// Claims that run out end their polling reservations as they are
	// removed.
	gone, err := db.Claims().Expire(ctx, now.Add(2*time.Minute))
	if err != nil || len(gone) != 2 {
		t.Fatalf("Expire: %d gone, %v; want 2", len(gone), err)
	}
	for _, c := range []string{"c-ghost", "c-after"} {
		if r, _, _ := claimReservation(t, db, c); r.open || r.why != usage.ReleasedClaimEnd {
			t.Errorf("%s after it ran out: %+v; want ended as claim_end", c, r)
		}
	}
}

func TestHandOutJoinsNewWorkStart(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	now := time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC)
	chain := ReserveChain{Repo: "acme/app", Budgets: []ReserveBudget{repoBudget(1000)}, Now: now}
	// A start for new work reserved its setup and smallest task as one
	// reservation for no task in particular.
	st := reserveIn(t, db, chain, ReserveItem{StartID: "s-1", Kind: usage.ReserveTask, HighEnd: 120})
	if st.Held || len(st.IDs) != 1 {
		t.Fatalf("start: %+v", st)
	}
	// Its first hand-out joins it and reserves only what is above it.
	r := reserveIn(t, db, chain, ReserveItem{StartID: "s-1", ClaimID: "c-1", Kind: usage.ReserveTask, Task: "#5", HighEnd: 150})
	if r.Held || len(r.IDs) != 1 {
		t.Fatalf("first hand-out: %+v", r)
	}
	if got := openSum(t, db); got != 150 {
		t.Errorf("open after the first hand-out %v, want 120 + 30", got)
	}
	// Its second task reserves in full: the start's reservation is the
	// first claim's now.
	if r := reserveIn(t, db, chain, ReserveItem{StartID: "s-1", ClaimID: "c-2", Kind: usage.ReserveTask, Task: "#6", HighEnd: 100}); r.Held || len(r.IDs) != 1 {
		t.Fatalf("second hand-out: %+v", r)
	}
	if got := openSum(t, db); got != 250 {
		t.Errorf("open after the second hand-out %v, want 250", got)
	}
	// And a run's second task is held when it doesn't fit.
	small := ReserveChain{Repo: "acme/app", Budgets: []ReserveBudget{repoBudget(300)}, Now: now}
	if r := reserveIn(t, db, small, ReserveItem{StartID: "s-1", ClaimID: "c-3", Kind: usage.ReserveTask, Task: "#7", HighEnd: 100}); !r.Held {
		t.Errorf("third hand-out over the budget: %+v; want held", r)
	}
}
