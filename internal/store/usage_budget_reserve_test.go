package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mergepace/mergepace/internal/settings"
	"github.com/mergepace/mergepace/internal/usage"
)

// reserveIn runs ReserveTx in a transaction of its own, committed only when
// nothing was held.
func reserveIn(t *testing.T, db *DB, chain ReserveChain, items ...ReserveItem) Reserved {
	t.Helper()
	ctx := context.Background()
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	r, err := ReserveTx(ctx, tx, chain, items)
	if err != nil {
		t.Fatalf("ReserveTx: %v", err)
	}
	if !r.Held {
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

// repoBudget is a budget of amount every 5 hours at acme/app.
func repoBudget(amount int64) ReserveBudget {
	return ReserveBudget{Level: BudgetLevel{Kind: BudgetRepo, Key: "github.com:7"},
		Budget: usage.ChainBudget{Level: "github.com:7", Budget: settings.Budget{Amount: amount, Window: settings.WindowRolling, Hours: 5}}}
}

// orgBudget is a budget of amount every 5 hours at acme's organization.
func orgBudget(amount int64) ReserveBudget {
	return ReserveBudget{Level: BudgetLevel{Kind: BudgetOrg, Key: "github.com:1"},
		Budget: usage.ChainBudget{Level: "github.com:1", Budget: settings.Budget{Amount: amount, Window: settings.WindowRolling, Hours: 5}}}
}

// openSum is what acme/app's open reservations still reserve.
func openSum(t *testing.T, db *DB) float64 {
	t.Helper()
	var n float64
	if err := db.pool.QueryRow(context.Background(), `SELECT coalesce(sum(high_end - used), 0) FROM usage_reservations
		WHERE released_at IS NULL`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestReserveConcurrentWriters(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC)
	chain := ReserveChain{Repo: "acme/app", Budgets: []ReserveBudget{repoBudget(100), orgBudget(1000)}, Now: now}
	// Two server copies hand out 60 each against 85 for new work. The
	// first has reserved and not committed yet when the second checks:
	// without the locks the second would read no reservation and pass.
	tx1, err := db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx1.Rollback(ctx)
	first, err := ReserveTx(ctx, tx1, chain, []ReserveItem{{StartID: "s-1", Kind: usage.ReserveSetup, HighEnd: 60}})
	if err != nil || first.Held {
		t.Fatalf("first writer: %+v, %v", first, err)
	}
	type answer struct {
		r   Reserved
		err error
	}
	done := make(chan answer, 1)
	go func() {
		tx2, err := db.pool.Begin(ctx)
		if err != nil {
			done <- answer{err: err}
			return
		}
		defer tx2.Rollback(ctx)
		r, err := ReserveTx(ctx, tx2, chain, []ReserveItem{{StartID: "s-2", Kind: usage.ReserveSetup, HighEnd: 60}})
		if err == nil && !r.Held {
			err = tx2.Commit(ctx)
		}
		done <- answer{r, err}
	}()
	// Commit the first once the second waits for a level's lock (or if
	// it answered without waiting, which the check below refuses).
	var second answer
	answered := false
	for waiting := false; !waiting && !answered; {
		select {
		case second = <-done:
			answered = true
		default:
			if err := db.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE locktype = 'advisory' AND NOT granted
				AND database = (SELECT oid FROM pg_database WHERE datname = current_database()))`).Scan(&waiting); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tx1.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if !answered {
		second = <-done
	}
	if second.err != nil {
		t.Fatal(second.err)
	}
	if !second.r.Held || second.r.Hold.Why != usage.WhyUsageBudget || second.r.Hold.Budget.Counted != 60 {
		t.Errorf("second writer: %+v; want held for usage_budget with the first's 60 counted", second.r)
	}
	if got := openSum(t, db); got != 60 {
		t.Errorf("open reservations %v, want 60", got)
	}
}

func TestReserveFinishingWorkOnly(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	now := time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC)
	ctx := context.Background()
	// 80 reported, 20 minutes ago, in the repository's bucket (it is
	// named by the repository's name).
	if _, err := db.pool.Exec(ctx, `INSERT INTO usage_buckets (level_kind, level_key, tier, bucket, reported) VALUES ('repo', 'ACME/app', 'strong', $1, 79.5)`,
		usage.BucketStart(now.Add(-20*time.Minute))); err != nil {
		t.Fatal(err)
	}
	// Reported usage older than the window counts nothing.
	if _, err := db.pool.Exec(ctx, `INSERT INTO usage_buckets (level_kind, level_key, tier, bucket, reported) VALUES ('repo', 'acme/app', 'strong', $1, 1000)`,
		usage.BucketStart(now.Add(-6*time.Hour))); err != nil {
		t.Fatal(err)
	}
	chain := ReserveChain{Repo: "acme/app", Budgets: []ReserveBudget{repoBudget(100)}, Now: now}
	r := reserveIn(t, db, chain, ReserveItem{StartID: "s-new", Kind: usage.ReserveTask, Task: "#5", HighEnd: 10, Tier: "strong"})
	if !r.Held || r.Hold.Why != usage.WhyUsageBudget || r.Item != 0 || r.Hold.Budget.Counted != 80 {
		t.Errorf("new work into the reserve: %+v; want held for usage_budget with 80 counted", r)
	}
	if got := openSum(t, db); got != 0 {
		t.Errorf("a held reservation was written: %v open", got)
	}
	r = reserveIn(t, db, chain, ReserveItem{StartID: "s-fix", Kind: usage.ReserveFix, PR: 9, HighEnd: 10, Tier: "strong", Finishing: true})
	if r.Held || len(r.IDs) != 1 {
		t.Fatalf("finishing work should use the reserve: %+v", r)
	}
	// Now 90 counted: even finishing work can't pass the amount.
	r = reserveIn(t, db, chain, ReserveItem{StartID: "s-fix2", Kind: usage.ReserveReview, PR: 9, HighEnd: 11, Finishing: true})
	if !r.Held || r.Hold.Budget.Counted != 90 {
		t.Errorf("finishing work over the amount: %+v; want held with 90 counted", r)
	}
	// All or none: the second item doesn't fit, so the first isn't written.
	r = reserveIn(t, db, chain,
		ReserveItem{StartID: "s-two", Kind: usage.ReserveSetup, HighEnd: 5, Finishing: true},
		ReserveItem{StartID: "s-two", Kind: usage.ReserveFix, PR: 3, HighEnd: 6, Finishing: true})
	if !r.Held || r.Item != 1 {
		t.Errorf("two items over the amount: %+v; want the second held", r)
	}
	if got := openSum(t, db); got != 10 {
		t.Errorf("open reservations %v, want only the fix's 10", got)
	}
}

func TestReserveSpreadLine(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	// An hour into a weekly window from Monday 00:00: about 20% of it
	// is under the spread line for new work.
	now := time.Date(2026, 11, 16, 1, 0, 0, 0, time.UTC)
	week := ReserveBudget{Level: BudgetLevel{Kind: BudgetRepo},
		Budget: usage.ChainBudget{Budget: settings.Budget{Amount: 1000, Window: settings.WindowFixed, Every: settings.EveryWeek, Day: "mon", At: "00:00"}}}
	chain := ReserveChain{Repo: "acme/app", Budgets: []ReserveBudget{week}, Now: now}
	r := reserveIn(t, db, chain, ReserveItem{StartID: "s-1", Kind: usage.ReserveSetup, HighEnd: 300})
	if !r.Held || r.Hold.Why != usage.WhyUsagePace || r.Hold.Until.IsZero() {
		t.Errorf("new work above the spread line: %+v; want usage_pace with a time", r)
	}
	if r := reserveIn(t, db, chain, ReserveItem{StartID: "s-1", Kind: usage.ReserveSetup, HighEnd: 150}); r.Held {
		t.Errorf("new work under the spread line: %+v", r)
	}
	if r := reserveIn(t, db, chain, ReserveItem{StartID: "s-2", Kind: usage.ReserveFix, PR: 4, HighEnd: 300, Finishing: true}); r.Held {
		t.Errorf("finishing work isn't spread: %+v", r)
	}
}

func TestReservePollingOnlyInRepository(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	now := time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC)
	ctx := context.Background()
	// Another repository of the organization holds 80 of its 100, and a
	// polling agent there 50 that the organization doesn't count.
	for _, q := range []string{
		`INSERT INTO usage_reservations (repo, start_id, kind, high_end, created) VALUES ('acme/other', 's-o', 'task', 80, $1)`,
		`INSERT INTO usage_reservations (repo, claim_id, kind, high_end, created) VALUES ('acme/other', 'c-o', 'task', 50, $1)`,
		`INSERT INTO usage_reservations (repo, start_id, kind, high_end, created) VALUES ('elsewhere/app', 's-e', 'task', 500, $1)`,
	} {
		if _, err := db.pool.Exec(ctx, q, now); err != nil {
			t.Fatal(err)
		}
	}
	chain := ReserveChain{Repo: "acme/app", Budgets: []ReserveBudget{repoBudget(100), orgBudget(100)}, Now: now}
	r := reserveIn(t, db, chain, ReserveItem{StartID: "s-1", Kind: usage.ReserveSetup, HighEnd: 10})
	if !r.Held || r.Hold.Budget.Level != "github.com:1" || r.Hold.Budget.Counted != 80 || r.Hold.Budget.Visible {
		t.Errorf("a run over the organization's budget: %+v; want held by it, 80 counted, amounts not shown", r)
	}
	poll := reserveIn(t, db, chain, ReserveItem{ClaimID: "c-1", Kind: usage.ReserveTask, Task: "#5", HighEnd: 60})
	if poll.Held || len(poll.IDs) != 1 {
		t.Fatalf("a polling agent counts only in its repository: %+v", poll)
	}
	// Its repository's budget counts it.
	r = reserveIn(t, db, chain, ReserveItem{ClaimID: "c-2", Kind: usage.ReserveTask, Task: "#6", HighEnd: 30})
	if !r.Held || r.Hold.Budget.Level != "github.com:7" || r.Hold.Budget.Counted != 60 {
		t.Errorf("a second polling hand-out: %+v; want held by the repository with 60 counted", r)
	}

	// Its reservation ends with its claim; a run's doesn't.
	run := reserveIn(t, db, ReserveChain{Repo: "acme/app", Now: now}, ReserveItem{StartID: "s-2", ClaimID: "c-1", Kind: usage.ReserveTask, Task: "#7", HighEnd: 5})
	n, err := endClaim(t, db, ReserveChain{Repo: "acme/app", Budgets: chain.Budgets, Now: now.Add(time.Hour)}, "c-1")
	if err != nil || n != 1 {
		t.Fatalf("EndClaimTx = %d, %v; want 1 ended", n, err)
	}
	if got := reservation(t, db, poll.IDs[0]); got.open || got.why != usage.ReleasedClaimEnd {
		t.Errorf("the polling claim's reservation: %+v; want ended as claim_end", got)
	}
	// Ending it again ends nothing.
	if n, err := endClaim(t, db, ReserveChain{Repo: "acme/app", Now: now.Add(2 * time.Hour)}, "c-1"); err != nil || n != 0 {
		t.Errorf("ending the claim again = %d, %v", n, err)
	}
	if got := reservation(t, db, run.IDs[0]); !got.open {
		t.Error("a run's reservation ended with its claim")
	}
}

func endClaim(t *testing.T, db *DB, chain ReserveChain, claim string) (int64, error) {
	t.Helper()
	ctx := context.Background()
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	n, err := EndClaimTx(ctx, tx, chain, claim)
	if err != nil {
		return n, err
	}
	return n, tx.Commit(ctx)
}

func TestReserveTakeover(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	now := time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC)
	chain := ReserveChain{Repo: "acme/app", Budgets: []ReserveBudget{repoBudget(1000), orgBudget(1000)}, Now: now}
	old := reserveIn(t, db, chain, ReserveItem{StartID: "s-0a", ClaimID: "c-old", Kind: usage.ReserveTask, Task: "#5", Tier: "strong", HighEnd: 100})
	if old.Held || len(old.IDs) != 1 {
		t.Fatalf("first hand-out: %+v", old)
	}
	ctx := context.Background()
	if _, err := db.pool.Exec(ctx, `UPDATE usage_reservations SET used = 30 WHERE id = $1`, old.IDs[0]); err != nil {
		t.Fatal(err)
	}
	// A new run takes the claim over, its estimate at 90: the 70 still
	// open moves, and only 20 more is reserved.
	r := reserveIn(t, db, chain, ReserveItem{StartID: "s-0b", ClaimID: "c-new", TakeOver: "c-old", Kind: usage.ReserveTask, Task: "#5", Tier: "strong", HighEnd: 90})
	if r.Held || len(r.IDs) != 2 {
		t.Fatalf("takeover: %+v; want the moved reservation and 20 more", r)
	}
	if got := reservation(t, db, old.IDs[0]); got.open || got.why != usage.ReleasedTakeover {
		t.Errorf("the old claim's reservation: %+v; want ended as takeover_moved", got)
	}
	var start, claim, task string
	var high, used, oldHigh float64
	if err := db.pool.QueryRow(ctx, `SELECT start_id, claim_id, task, high_end, used FROM usage_reservations WHERE id = $1`, r.IDs[0]).
		Scan(&start, &claim, &task, &high, &used); err != nil {
		t.Fatal(err)
	}
	if start != "s-0b" || claim != "c-new" || task != "#5" || high != 70 || used != 0 {
		t.Errorf("moved reservation: %s %s %s %v/%v; want s-0b c-new #5 70/0", start, claim, task, high, used)
	}
	if err := db.pool.QueryRow(ctx, `SELECT high_end FROM usage_reservations WHERE id = $1`, old.IDs[0]).Scan(&oldHigh); err != nil {
		t.Fatal(err)
	}
	if oldHigh != 30 {
		t.Errorf("the old run keeps a high end of %v, want what it used (30): the rest isn't its own any more", oldHigh)
	}
	// Counted once: 70 moved + 20 more.
	if got := openSum(t, db); got != 90 {
		t.Errorf("open after the takeover %v, want 90", got)
	}
	// The old run's reports no longer fill what moved.
	addCounted(t, db, budgetReport("r-old", "s-0a", "snapshot", 100), now.Add(time.Minute), &BudgetCount{})
	if got := openSum(t, db); got != 90 {
		t.Errorf("open after the old run's report %v, want 90 still", got)
	}

	// A takeover that doesn't fit changes nothing.
	tight := ReserveChain{Repo: "acme/app", Budgets: []ReserveBudget{repoBudget(100)}, Now: now}
	h := reserveIn(t, db, tight, ReserveItem{StartID: "s-0c", ClaimID: "c-third", TakeOver: "c-new", Kind: usage.ReserveTask, Task: "#5", HighEnd: 200})
	if !h.Held {
		t.Fatalf("a takeover over the budget: %+v; want held", h)
	}
	if got := reservation(t, db, r.IDs[0]); !got.open {
		t.Error("a held takeover moved the reservation")
	}

	// A polling claim's reservation moved to a run now counts in shared
	// budgets too, so it must fit them.
	poll := reserveIn(t, db, chain, ReserveItem{ClaimID: "c-poll", Kind: usage.ReserveTask, Task: "#8", HighEnd: 60})
	if poll.Held {
		t.Fatalf("polling hand-out: %+v", poll)
	}
	small := ReserveChain{Repo: "acme/app", Budgets: []ReserveBudget{repoBudget(1000), orgBudget(150)}, Now: now}
	h = reserveIn(t, db, small, ReserveItem{StartID: "s-0d", ClaimID: "c-run", TakeOver: "c-poll", Kind: usage.ReserveTask, Task: "#8", HighEnd: 60})
	if !h.Held || h.Hold.Budget.Level != "github.com:1" {
		t.Errorf("moving 60 into an organization with 90 of 150 counted (85%% for new work): %+v; want held by it", h)
	}
	h = reserveIn(t, db, small, ReserveItem{StartID: "s-0d", ClaimID: "c-run", TakeOver: "c-poll", Kind: usage.ReserveTask, Task: "#8", HighEnd: 60, Finishing: true})
	if h.Held || len(h.IDs) != 1 {
		t.Errorf("finishing work moved into the reserve: %+v", h)
	}
}

func TestReserveHandOutLessStart(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	now := time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC)
	chain := ReserveChain{Repo: "acme/app", Budgets: []ReserveBudget{repoBudget(1000)}, Now: now}
	// The start reserved its setup and the task it was started for.
	st := reserveIn(t, db, chain,
		ReserveItem{StartID: "s-1", Kind: usage.ReserveSetup, HighEnd: 20},
		ReserveItem{StartID: "s-1", Kind: usage.ReserveTask, Task: "#5", HighEnd: 100})
	if st.Held || len(st.IDs) != 2 {
		t.Fatalf("start: %+v", st)
	}
	// Its hand-out of #5 reserves only what its estimate is above that,
	// and the start's reservation joins the claim.
	r := reserveIn(t, db, chain, ReserveItem{StartID: "s-1", ClaimID: "c-1", Kind: usage.ReserveTask, Task: "#5", HighEnd: 130})
	if r.Held || len(r.IDs) != 1 {
		t.Fatalf("hand-out: %+v", r)
	}
	if got := openSum(t, db); got != 150 {
		t.Errorf("open %v, want 20 + 100 + 30", got)
	}
	var claim string
	if err := db.pool.QueryRow(context.Background(), `SELECT claim_id FROM usage_reservations WHERE id = $1`, st.IDs[1]).Scan(&claim); err != nil {
		t.Fatal(err)
	}
	if claim != "c-1" {
		t.Errorf("the start's reservation for #5 has claim %q, want c-1", claim)
	}
	// Another task, or another run, reserves in full.
	if r := reserveIn(t, db, chain, ReserveItem{StartID: "s-1", ClaimID: "c-2", Kind: usage.ReserveTask, Task: "#6", HighEnd: 40}); r.Held || len(r.IDs) != 1 {
		t.Errorf("second task: %+v", r)
	}
	if got := openSum(t, db); got != 190 {
		t.Errorf("open %v, want 190", got)
	}
}

func TestReserveRefusesWhatItCantWrite(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC)
	chain := ReserveChain{Repo: "acme/app", Budgets: []ReserveBudget{repoBudget(100)}, Now: now}
	for name, c := range map[string]struct {
		chain ReserveChain
		item  ReserveItem
	}{
		"unknown kind":          {chain, ReserveItem{StartID: "s-1", Kind: "lunch", HighEnd: 1}},
		"no start and no claim": {chain, ReserveItem{Kind: usage.ReserveTask, HighEnd: 1}},
		"negative high end":     {chain, ReserveItem{StartID: "s-1", Kind: usage.ReserveTask, HighEnd: -1}},
		"takeover of itself":    {chain, ReserveItem{StartID: "s-1", ClaimID: "c", TakeOver: "c", Kind: usage.ReserveTask}},
		"takeover, no claim":    {chain, ReserveItem{StartID: "s-1", TakeOver: "c", Kind: usage.ReserveTask}},
		"long start ID":         {chain, ReserveItem{StartID: strings.Repeat("s", 35), Kind: usage.ReserveTask}},
		"no time":               {ReserveChain{Repo: "acme/app"}, ReserveItem{StartID: "s-1", Kind: usage.ReserveTask}},
		"unknown level": {ReserveChain{Repo: "acme/app", Now: now, Budgets: []ReserveBudget{{Level: BudgetLevel{Kind: "team"}}}},
			ReserveItem{StartID: "s-1", Kind: usage.ReserveTask, HighEnd: 1}},
	} {
		tx, err := db.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ReserveTx(ctx, tx, c.chain, []ReserveItem{c.item}); err == nil {
			t.Errorf("%s: no error", name)
		}
		_ = tx.Rollback(ctx)
	}
	// A snapshot older than the locks could miss another copy's
	// reservation.
	tx, err := db.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := ReserveTx(ctx, tx, chain, []ReserveItem{{StartID: "s-1", Kind: usage.ReserveTask, HighEnd: 1}}); err == nil {
		t.Error("a REPEATABLE READ transaction was accepted")
	}
	if got := openSum(t, db); got != 0 {
		t.Errorf("a refused reservation was written: %v", got)
	}
}

// reserveKind adds a reservation of kind for start, released with why when
// why isn't "".
func reserveKind(t *testing.T, db *DB, start, kind string, high float64, created time.Time, why string) int64 {
	t.Helper()
	var id int64
	var at *time.Time
	if why != "" {
		at = &created
	}
	if err := db.pool.QueryRow(context.Background(), `INSERT INTO usage_reservations (repo, start_id, kind, tier, high_end, created, released_at, released_why)
		VALUES ('acme/app', $1, $2, 'strong', $3, $4, $5, $6) RETURNING id`, start, kind, high, created, at, why).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// assumedFor is start's assumed amount; ok is false when it has none.
func assumedFor(t *testing.T, db *DB, start string) (float64, bool) {
	t.Helper()
	var n float64
	err := db.pool.QueryRow(context.Background(), `SELECT amount FROM usage_assumed WHERE start_id = $1`, start).Scan(&n)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return n, true
}
