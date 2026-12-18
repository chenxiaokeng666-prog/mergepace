package store

// Per-run limits (docs/design/usage/README.md, "Per run" and "What agents
// are told"; #315): what a run used and reserved, read at each of its calls
// to check "most usage per run", and the reservation of a reviewer run's
// review hand-out, made outside any claim.

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mergepace/mergepace/internal/usage"
)

// RunUsed is what one run, named by its start ID, used and reserved.
type RunUsed struct {
	// Used is its usage as budgets count it: the largest of its reports'
	// totals (each snapshot is the run's total so far), ignored reports
	// left out.
	Used float64
	// Reserved is the high ends of every reservation the run made, open or
	// not: "twice what the run reserved" is twice this.
	Reserved float64
	// Role is its start's role; "" when the start isn't recorded.
	Role string
}

// RunUsed reads what start's run in repo used and reserved, fresh, with c's
// weights. A run without reports used 0.
func (db *DB) RunUsed(ctx context.Context, repo, start string, c *BudgetCount) (RunUsed, error) {
	repo, start = strings.TrimSpace(repo), strings.TrimSpace(start)
	if repo == "" || start == "" {
		return RunUsed{}, errors.New("RunUsed needs the repository and the start ID")
	}
	if c == nil {
		c = &BudgetCount{}
	}
	var out RunUsed
	err := pgx.BeginTxFunc(ctx, db.pool, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		run := usageRun{repo: repo, start: start}
		if err := run.describe(ctx, tx); err != nil {
			return err
		}
		out.Role = run.role
		// The time only matters for runs without a start ID, and this
		// call always has one.
		list, err := run.reports(ctx, tx, c, 0, time.Time{})
		if err != nil {
			return err
		}
		totals := make([]float64, len(list))
		for i, r := range list {
			totals[i] = r.total
		}
		out.Used = usage.Counted(totals)
		// Under every name the run reserved with (describe resolved
		// them): a rename since doesn't leave its earlier reservations
		// out of "twice what the run reserved", as usageRun.cap counts.
		return tx.QueryRow(ctx, `SELECT coalesce(sum(high_end), 0) FROM usage_reservations
			WHERE lower(repo) = ANY($1) AND start_id = $2 AND start_id <> ''`, run.nameList(), start).Scan(&out.Reserved)
	})
	return out, err
}

// ErrRunNotInFlight: ReserveRun was given a start that isn't a recorded
// start of the repository still in flight, so nothing would end its
// reservation.
var ErrRunNotInFlight = errors.New("the run isn't a start of this repository in flight")

// ReserveRun reserves item for a run's hand-out made outside any claim (a
// reviewer run's review hand-out on can_merge), in its own transaction,
// under the budget levels' locks (ReserveTx): two server copies can't both
// pass one budget. item.StartID must be a start of chain.Repo still in
// flight (ErrRunNotInFlight otherwise): its reservation ends with the run
// ("When reservations end"). What the run's start already reserved for the
// same kind of work on the same pull request counts towards it, and so does
// an earlier hand-out's reservation of the same pull request, so asking
// again reserves nothing more. When Held, nothing was written.
func (db *DB) ReserveRun(ctx context.Context, chain ReserveChain, item ReserveItem) (Reserved, error) {
	if strings.TrimSpace(item.StartID) == "" {
		return Reserved{}, ErrRunNotInFlight
	}
	var out Reserved
	err := pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		in, err := runInFlight(ctx, tx, chain.Repo, item.StartID)
		if err != nil {
			return err
		}
		if !in {
			return ErrRunNotInFlight
		}
		r, err := ReserveTx(ctx, tx, chain, []ReserveItem{item})
		if err != nil {
			return err
		}
		out = r
		if r.Held {
			return errNotReserved
		}
		return nil
	})
	if errors.Is(err, errNotReserved) {
		return out, nil
	}
	return out, err
}
