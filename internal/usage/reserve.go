package usage

// How a run's reports count in budgets (docs/design/usage/README.md, "Who
// may report what", "Reservations", "When reservations end" and "What
// counts in a window"; build step U12, part 2), and how the reservations
// one decision makes add up when they are checked (FitsAll; "Checking a
// budget", part 3).
//
// Everything here is pure: the store reads a run's reports and open
// reservations in the report's or the hand-out's own transaction, under
// the budget levels' locks, and uses these rules to decide what to write.
//
// Reports are totals so far, so a run has counted the largest total any of
// its reports gave: a repeated or lost snapshot changes nothing, and each
// report adds only what is new. In shared budgets (the server's, an
// organization's or a project's) a run counts at most its cap; the rest
// counts only in its repository's.

import (
	"math"
	"slices"
	"time"
)

// NoCap is a cap that limits nothing.
const NoCap = math.MaxFloat64

// Counted is what a run has counted after reports with these totals, in
// the order they were received: the largest of them (never below 0).
func Counted(totals []float64) float64 {
	var m float64
	for _, t := range totals {
		m = math.Max(m, t)
	}
	return m
}

// Shared is how much of a run's counted usage counts in shared budgets:
// at most cap (NoCap, or a cap of 0 or below, limits nothing: a cap that
// isn't known counts everything, the strictest).
func Shared(counted, cap float64) float64 {
	if cap <= 0 {
		return counted
	}
	return math.Min(counted, cap)
}

// Added is what a report with total adds to its run's counted usage, given
// what the run counted before it, in its repository's budgets (own) and in
// shared budgets (shared).
func Added(before, total, cap float64) (own, shared float64) {
	after := math.Max(before, total)
	return after - before, Shared(after, cap) - Shared(before, cap)
}

// Contributions is what each of a run's reports added when it was counted,
// in order: the repository's part and the shared part of each. Leaving a
// report out of totals and comparing gives what taking it out changes.
func Contributions(totals []float64, cap float64) (own, shared []float64) {
	own, shared = make([]float64, len(totals)), make([]float64, len(totals))
	var before float64
	for i, t := range totals {
		t = math.Max(t, 0)
		own[i], shared[i] = Added(before, t, cap)
		before = math.Max(before, t)
	}
	return own, shared
}

// Held is one of a run's open reservations, oldest first: its high end and
// the usage already set against it.
type Held struct {
	HighEnd, Used float64
}

// open is what is still reserved: never below 0.
func (h Held) open() float64 { return math.Max(0, h.HighEnd-h.Used) }

// Fill sets add, new usage of the run, against its open reservations
// oldest first, each up to its high end. used is each reservation's usage
// after it; above is what was left over: usage above reservation, which
// counts in the buckets like the rest but fills nothing.
func Fill(held []Held, add float64) (used []float64, above float64) {
	used = make([]float64, len(held))
	add = math.Max(add, 0)
	for i, h := range held {
		f := math.Min(add, h.open())
		used[i] = h.Used + f
		add -= f
	}
	return used, add
}

// Unfill takes take, usage taken out of a run (an ignored report), back
// from its open reservations newest first, so what they still reserve grows
// again. used is each reservation's usage after it (never below 0).
func Unfill(held []Held, take float64) (used []float64) {
	used = make([]float64, len(held))
	take = math.Max(take, 0)
	for i := len(held) - 1; i >= 0; i-- {
		f := math.Min(take, math.Max(0, held[i].Used))
		used[i] = held[i].Used - f
		take -= f
	}
	return used
}

// RunCap is a run's cap in shared budgets: limit when the per-run usage
// limit is set (above 0), else twice what the run reserved when the
// default applies (twice is true) and it reserved anything. Otherwise
// NoCap: a run with nothing reserved, or no limit, counts in full.
func RunCap(limit int64, twice bool, reserved float64) float64 {
	switch {
	case limit > 0:
		return float64(limit)
	case twice && reserved > 0:
		return 2 * reserved
	}
	return NoCap
}

// BucketStart is the start of the BucketSize bucket that holds at.
func BucketStart(at time.Time) time.Time { return at.UTC().Truncate(BucketSize) }

// The kinds of reservation (docs/design/usage/README.md, "Data › Tables").
const (
	ReserveSetup  = "setup"
	ReserveTask   = "task"
	ReserveFix    = "fix"
	ReserveReview = "review"
	ReserveMerger = "merger"
)

// ReserveKinds are the kinds a reservation may have.
var ReserveKinds = []string{ReserveSetup, ReserveTask, ReserveFix, ReserveReview, ReserveMerger}

// Why a reservation ended (its released_why).
const (
	ReleasedFinal    = "final"
	ReleasedAssumed  = "assumed"
	ReleasedClaimEnd = "claim_end"
	ReleasedTakeover = "takeover_moved"
	// ReleasedRefused: the launcher refused the fire (limited or failed),
	// so the run never started ("When reservations end", rule 1).
	ReleasedRefused = "refused"
)

// When a run with a start ID counts as ended without a final report
// (docs/design/usage/README.md, "When reservations end", rules 3 and 4).
const (
	// EndAfterClaim is how long after its last claim ended, with no call
	// since, a run counts as ended.
	EndAfterClaim = 30 * time.Minute
	// EndAfterCall is how long after its last call a run counts as ended
	// (a run that never called in: after its start).
	EndAfterCall = 3 * time.Hour
	// NotWorkingAfter is how soon a start has to call in; one that hasn't
	// is marked not working and ends at once (the launch design's call-in
	// rule).
	NotWorkingAfter = 10 * time.Minute
)

// RunActivity is what is known of a run with a start ID: when it started,
// its calls and its claims.
type RunActivity struct {
	Started time.Time
	// LastCall is the run's last call to Mergepace; zero when it made none.
	LastCall time.Time
	// OpenClaims counts its claims not ended yet; LastClaimEnd is when its
	// last ended claim ended (zero: none ended).
	OpenClaims   int
	LastClaimEnd time.Time
}

// RunEnded says whether a run counts as ended at now without a final
// report, and whether it never called in (only its setup reservation is
// then assumed). A run that never called in is ended once it is
// NotWorkingAfter old. Otherwise, while it holds a claim it hasn't ended;
// once none is held, it ended EndAfterClaim after its last claim ended
// with no call since, or EndAfterCall after its last call.
func RunEnded(a RunActivity, now time.Time) (ended, neverCalled bool) {
	if a.Started.IsZero() || now.Before(a.Started) {
		return false, false
	}
	if a.LastCall.IsZero() {
		return !now.Before(a.Started.Add(NotWorkingAfter)), true
	}
	if a.OpenClaims > 0 {
		return false, false
	}
	if !a.LastClaimEnd.IsZero() && !a.LastCall.After(a.LastClaimEnd) && !now.Before(a.LastClaimEnd.Add(EndAfterClaim)) {
		return true, false
	}
	return !now.Before(a.LastCall.Add(EndAfterCall)), false
}

// Assumed is a run's assumed usage: the high ends of every reservation it
// made less what it already reported, never below 0.
func Assumed(highEnds, reported float64) float64 {
	if math.IsNaN(highEnds) {
		return math.MaxFloat64
	}
	return math.Max(0, highEnds-math.Max(reported, 0))
}

// Where a Want must fit.
const (
	// InAll is every budget in the chain: work of a run with a start ID.
	InAll = iota
	// InRepo is only the repository's own budgets: work of an agent that
	// polls (no start ID), which never counts in shared budgets.
	InRepo
	// InShared is only the shared budgets: a reservation already counted
	// in its repository that a takeover moves to a run with a start ID.
	InShared
)

// Want is one reservation a decision must fit: its tier ("" or one not
// known: every tier's budgets), its amount and where it counts. New work
// may use neither a budget's reserve nor more than its spread line; only
// work in flight (the fixer for a broken main, reviews, merges, requested
// changes) is Finishing, so the zero value is the strictest.
type Want struct {
	Tier      string
	Amount    int64
	Finishing bool
	In        int
}

// Check is one budget a decision checks: its state now and whether it is
// the repository's own (every other budget is shared).
type Check struct {
	State BudgetState
	Own   bool
}

// FitsAll says whether every want fits, in order, each counted in the
// budgets it fits before the next is checked (the reservations a decision
// makes add up). When one doesn't, it gives the Hold (as Fits) and that
// want's index, and nothing is to be reserved. checks are not changed.
func FitsAll(checks []Check, wants []Want, now time.Time) (Hold, int, bool) {
	cs := slices.Clone(checks)
	for i, w := range wants {
		var states []BudgetState
		var idx []int
		for j, c := range cs {
			if (w.In == InRepo && !c.Own) || (w.In == InShared && c.Own) {
				continue
			}
			states, idx = append(states, c.State), append(idx, j)
		}
		if h, ok := Fits(states, w.Tier, w.Amount, !w.Finishing, now); !ok {
			return h, i, false
		}
		amount := max(0, w.Amount)
		for _, j := range idx {
			s := &cs[j].State
			if !matches(s.Tier, w.Tier) {
				continue
			}
			s.Counted = addSat(s.Counted, amount)
			s.open = addSat(s.open, amount)
			if s.PaceRoom >= 0 {
				s.PaceRoom = max(0, s.PaceRoom-amount)
			}
		}
	}
	return Hold{}, -1, true
}

// Ceil is usage stored as a float as a whole amount, rounded up so that a
// part of a token still counts (never below 0; the largest int64 when it
// can't be read, the strictest).
func Ceil(v float64) int64 {
	switch {
	case math.IsNaN(v) || v >= math.MaxInt64:
		return math.MaxInt64
	case v <= 0:
		return 0
	}
	return int64(math.Ceil(v))
}
