package usage

// Budget state: what each usage budget counts now and how much room is left
// (docs/design/usage/README.md, "Usage budgets", "What counts in a window"
// and the dispatcher's BudgetState; build step U12, part 1).
//
// Everything here is pure: the caller reads a level's buckets, assumed usage
// and open reservations fresh (in the reserving transaction, under the
// level's lock) and passes them in with the time. Nothing is read from a
// cache and nothing is written. Where an input can't be read, it counts as
// the strictest it could mean (fail closed): an unreadable window counts the
// longest rolling window, usage of an unknown tier counts against every tier
// budget, a negative estimate counts as nothing rather than giving room back.

import (
	"slices"
	"strconv"
	"time"

	"github.com/mergepace/mergepace/internal/settings"
)

const (
	// BucketSize is the length of one usage bucket.
	BucketSize = 10 * time.Minute
	// MaxBuckets is the most buckets one budget reads: 7 days of them, the
	// longest window.
	MaxBuckets = int(time.Duration(settings.MaxRollingHours) * time.Hour / BucketSize)

	// spreadAhead is the part of a spread budget new work may use ahead of
	// the clock: 20% of the amount, as amount/spreadAhead.
	spreadAhead = 5
	// leftoverTime is the end of a fixed window in which "use what's left
	// before the reset" ignores spreading.
	leftoverTime = time.Hour
)

// The Why codes Fits gives for a hold (the codes agents are told).
const (
	WhyUsageBudget = "usage_budget"
	WhyUsagePace   = "usage_pace"
)

// ChainBudget is one budget in a repository's chain, with what State needs
// to know about it besides the usage.
type ChainBudget struct {
	// Level is the level's key ("" for the server) and Name what people
	// call the budget; an empty Name is filled in from the window ("every
	// 5 hours", "daily", "weekly").
	Level, Name string
	Budget      settings.Budget
	// Own is true for the repository's own budget. Shared budgets (set at
	// the server, an organization or a project) show amounts only when
	// SeesLevel is true: the people the state is for see every repository
	// at that level or are its admins. Agents never do.
	Own, SeesLevel bool
	// UseLeftover is "use what's left before the reset" in force.
	UseLeftover bool
}

// Bucket is usage counted in the BucketSize bucket that starts at Start,
// for work of one tier: reported usage or assumed usage, by the time it was
// reported or assumed.
type Bucket struct {
	Start time.Time
	Tier  string
	Usage int64
}

// Reservation is one open reservation: its tier and the open amount
// (its high end less the usage set against it).
type Reservation struct {
	Tier string
	Open int64
}

// BudgetState is one budget's state now (the dispatcher's BudgetState).
type BudgetState struct {
	Level, Name string
	Tier        string // "" = all work
	Amount      int64
	// Counted is reported + assumed usage in the window + open
	// reservations.
	Counted int64
	// PaceRoom is the room new work has under the spread line (never below
	// 0); -1 when the budget isn't spreading now.
	PaceRoom int64
	// Reserve is the part of Amount only work in flight may use.
	Reserve int64
	// FreesAt is when the budget frees up: a fixed window's next reset;
	// for a rolling window, when enough usage has left it for new work to
	// have room again (once there is room, when the next usage leaves).
	// Zero when no counted usage leaves the window (only reservations
	// fill it: they end with their runs).
	FreesAt time.Time
	// Visible says the people this state is for may see its amounts.
	Visible bool

	w      window
	open   int64   // the open reservations in Counted
	leaves []leave // rolling: counted usage, by when it leaves the window
}

// leave is usage that leaves a rolling window at at.
type leave struct {
	at    time.Time
	usage int64
}

// window is a budget's window as State reads it.
type window struct {
	fixed       bool
	length      time.Duration // rolling: its hours
	start, end  time.Time     // fixed: the window in progress
	spread      bool
	useLeftover bool
}

// State is budget b's state at now, from the level's reported usage
// buckets, its assumed usage buckets and its open reservations. A tier
// budget counts only work of its tier (the caller files usage under the
// tier of the agent doing the work: see WorkTier); work of an unknown tier
// counts against every budget.
func State(b ChainBudget, buckets, assumed []Bucket, open []Reservation, now time.Time) BudgetState {
	now = now.UTC()
	bud := b.Budget
	tier := bud.Tier
	if !knownTier(tier) {
		tier = "" // a tier we can't read counts all work
	}
	w := readWindow(bud, now)
	w.useLeftover = b.UseLeftover
	s := BudgetState{Level: b.Level, Name: b.Name, Tier: tier, Amount: bud.Amount,
		Visible: b.Own || b.SeesLevel, w: w}
	if s.Name == "" {
		s.Name = windowName(bud)
	}
	s.Reserve = reserveOf(bud)

	from := w.from(now)
	for _, src := range [][]Bucket{buckets, assumed} {
		for _, k := range src {
			if k.Usage <= 0 || !counts(tier, k.Tier) || !k.Start.Add(BucketSize).After(from) {
				continue
			}
			s.Counted = addSat(s.Counted, k.Usage)
			if !w.fixed {
				s.leaves = append(s.leaves, leave{at: k.Start.UTC().Add(BucketSize + w.length), usage: k.Usage})
			}
		}
	}
	for _, r := range open {
		if r.Open > 0 && counts(tier, r.Tier) {
			s.open = addSat(s.open, r.Open)
		}
	}
	s.Counted = addSat(s.Counted, s.open)
	slices.SortStableFunc(s.leaves, func(x, y leave) int { return x.at.Compare(y.at) })

	s.PaceRoom = -1
	if w.spreadsAt(now) {
		s.PaceRoom = max(0, paceLine(s.Amount, now.Sub(w.start), w.end.Sub(w.start))-s.Counted)
	}

	if w.fixed {
		s.FreesAt = w.end
	} else {
		line := s.Amount - s.Reserve
		if s.Counted <= line {
			if len(s.leaves) > 0 {
				s.FreesAt = s.leaves[0].at
			}
		} else {
			s.FreesAt = s.leftBy(s.Counted - line)
		}
	}
	return s
}

// Hold says why work doesn't fit a budget, and when it may fit (zero: not
// in sight, e.g. the estimate is bigger than the budget leaves).
type Hold struct {
	Why    string // WhyUsageBudget or WhyUsagePace
	Budget BudgetState
	Until  time.Time
}

// Fits says whether work of tier with the given estimate fits every
// matching budget: Counted + estimate within Amount (less Reserve for new
// work), and for new work also within PaceRoom. Work in flight (the fixer
// for a broken main, reviews, merges, requested changes) may use the
// reserve and isn't spread. When it doesn't fit, the Hold names the budget
// that frees last, and when (the latest time over every budget that holds
// it; zero when one of them doesn't free in sight). now is the time the
// states were made at.
func Fits(states []BudgetState, tier string, estimate int64, newWork bool, now time.Time) (Hold, bool) {
	estimate = max(0, estimate)
	var held Hold
	fits := true
	for _, s := range states {
		if !matches(s.Tier, tier) {
			continue
		}
		why := ""
		switch {
		case addSat(s.Counted, estimate) > s.line(newWork):
			why = WhyUsageBudget
		case newWork && s.PaceRoom >= 0 && estimate > s.PaceRoom:
			why = WhyUsagePace
		default:
			continue
		}
		until := s.fitsAt(estimate, newWork, now)
		if fits || later(until, held.Until) {
			held = Hold{Why: why, Budget: s, Until: until}
		}
		fits = false
	}
	return held, fits
}

// later says whether a is later than b, zero (not in sight) latest of all.
func later(a, b time.Time) bool {
	if b.IsZero() {
		return false
	}
	return a.IsZero() || a.After(b)
}

// line is the most Counted may reach.
func (s BudgetState) line(newWork bool) int64 {
	if newWork {
		return s.Amount - s.Reserve
	}
	return s.Amount
}

// fitsAt is the earliest time from now at which estimate fits s, if
// nothing else changes; zero when it doesn't in sight.
func (s BudgetState) fitsAt(estimate int64, newWork bool, now time.Time) time.Time {
	line := s.line(newWork)
	if !s.w.fixed {
		over := addSat(s.Counted, estimate) - line
		if over <= 0 {
			return now
		}
		return s.leftBy(over)
	}
	// This window, if the amount fits now: when the spread line lets it.
	if addSat(s.Counted, estimate) <= line {
		if t, ok := s.w.paceAt(s.Counted, s.Amount, estimate, newWork, s.w.start, s.w.end, now); ok {
			return t
		}
	}
	// The next window: only the open reservations are still counted.
	if addSat(s.open, estimate) > line {
		return time.Time{}
	}
	next := s.w.end.Add(s.w.end.Sub(s.w.start))
	if t, ok := s.w.paceAt(s.open, s.Amount, estimate, newWork, s.w.end, next, s.w.end); ok {
		return t
	}
	return time.Time{}
}

// leftBy is when at least n of the counted usage has left a rolling window;
// zero when it never does (the rest is reservations).
func (s BudgetState) leftBy(n int64) time.Time {
	var gone int64
	for _, l := range s.leaves {
		gone = addSat(gone, l.usage)
		if gone >= n {
			return l.at
		}
	}
	return time.Time{}
}

// paceAt is the earliest time, not before from, in the fixed window
// [start, end) at which new work of size estimate is under the spread line
// with counted already counted; ok is false when it isn't before end.
func (w window) paceAt(counted, amount, estimate int64, newWork bool, start, end, from time.Time) (time.Time, bool) {
	if !newWork || !w.spread {
		return from, true
	}
	if amount <= 0 {
		return time.Time{}, false
	}
	length := end.Sub(start)
	t := from
	if need := addSat(counted, estimate) - amount/spreadAhead; need > 0 {
		if need > amount {
			need = amount + 1 // past the end of the window
		}
		secs := (need*int64(length/time.Second) + amount - 1) / amount // round up
		t = start.Add(time.Duration(secs) * time.Second)
		if t.Before(from) {
			t = from
		}
	}
	if w.useLeftover {
		if last := end.Add(-leftoverTime); t.After(last) {
			t = maxTime(last, from)
		}
	}
	if !t.Before(end) {
		return time.Time{}, false
	}
	return t, true
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// paceLine is the spread line: amount × passed ÷ length + 20% of amount.
func paceLine(amount int64, passed, length time.Duration) int64 {
	if length <= 0 {
		return amount / spreadAhead
	}
	secs, total := int64(passed/time.Second), int64(length/time.Second)
	secs = min(max(secs, 0), total)
	// amount ≤ 10¹² and total ≤ 604,800 s: the product fits an int64.
	return amount*secs/total + amount/spreadAhead
}

// from is when the window in progress began.
func (w window) from(now time.Time) time.Time {
	if w.fixed {
		return w.start
	}
	return now.Add(-w.length)
}

// spreadsAt says whether new work is spread now: on for a spread fixed
// window, except in its last hour with "use what's left before the reset".
func (w window) spreadsAt(now time.Time) bool {
	if !w.fixed || !w.spread {
		return false
	}
	return !(w.useLeftover && !now.Before(w.end.Add(-leftoverTime)))
}

// readWindow reads a budget's window. One it can't read counts as the
// longest rolling window, which counts the most usage.
func readWindow(b settings.Budget, now time.Time) window {
	longest := window{length: time.Duration(settings.MaxRollingHours) * time.Hour}
	switch b.Window {
	case settings.WindowRolling:
		if b.Hours < settings.MinRollingHours || b.Hours > settings.MaxRollingHours {
			return longest
		}
		return window{length: time.Duration(b.Hours) * time.Hour}
	case settings.WindowFixed:
		hour, minute, ok := clock(b.At)
		if !ok {
			return longest
		}
		fw := Window{Kind: WindowFixed, Hour: hour, Minute: minute}
		switch b.Every {
		case settings.EveryDay:
		case settings.EveryWeek:
			d := slices.Index(settings.Weekdays, b.Day)
			if d < 0 {
				return longest
			}
			fw.Weekly, fw.Weekday = true, time.Weekday((d+1)%7) // Weekdays start on Monday
		default:
			return longest
		}
		end := fw.Reset(now)
		return window{fixed: true, start: fw.start(now), end: end, spread: b.Spreads()}
	}
	return longest
}

// clock reads "15:04".
func clock(s string) (hour, minute int, ok bool) {
	if len(s) != 5 || s[2] != ':' {
		return 0, 0, false
	}
	h, err1 := strconv.Atoi(s[:2])
	m, err2 := strconv.Atoi(s[3:])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 || s[0] == '+' || s[0] == '-' || s[3] == '+' || s[3] == '-' {
		return 0, 0, false
	}
	return h, m, true
}

// reserveOf is the budget's reserve. A percent that can't be right counts
// as the default when below 0 and as the whole budget above 100.
func reserveOf(b settings.Budget) int64 {
	p := b.ReservePercent()
	if p < 0 {
		p = settings.DefaultReservePercent
	}
	p = min(p, 100)
	return b.Amount * int64(p) / 100
}

// windowName is what people call a budget's window.
func windowName(b settings.Budget) string {
	switch {
	case b.Window == settings.WindowRolling && b.Hours == 1:
		return "every hour"
	case b.Window == settings.WindowRolling && b.Hours > 1:
		return "every " + strconv.Itoa(b.Hours) + " hours"
	case b.Window == settings.WindowFixed && b.Every == settings.EveryWeek:
		return "weekly"
	case b.Window == settings.WindowFixed:
		return "daily"
	}
	return "usage budget"
}

// WorkTier is the tier usage counts under: the launcher's tier for runs
// Mergepace started (it may run a light task on a stronger launcher, and
// that usage is strong usage), else the task's tier.
func WorkTier(launcherTier, taskTier string) string {
	if launcherTier != "" {
		return launcherTier
	}
	return taskTier
}

func knownTier(t string) bool { return slices.Contains(settings.BudgetTiers, t) }

// counts says whether usage of tier have counts in a budget for tier want
// ("" for all work). Usage of an unknown tier counts in every budget.
func counts(want, have string) bool {
	return want == "" || want == have || !knownTier(have)
}

// matches says whether work of tier must fit a budget for tier want.
func matches(want, tier string) bool { return counts(want, tier) }

// addSat adds without wrapping past the largest int64.
func addSat(a, b int64) int64 {
	if b > 0 && a > (1<<63-1)-b {
		return 1<<63 - 1
	}
	return a + b
}

// PlanHold holds starts and hand-outs until Until in every level of Scopes
// (level keys: the reporting repository's, and each level of its chain
// that turned on "holds all of [level]").
type PlanHold struct {
	Scopes []string
	Window string
	Until  time.Time
}

// NewPlanHold is the plan hold a report received at at makes, if any: one
// with a start ID whose plan window is used percent or more. It holds until
// that window's resets_at, clamped to its window's length from at; a window
// with no resets_at (or one that can't be read) holds for that whole
// length. A window already reset holds nothing. A percent outside 1 to 100
// counts as 1, the strictest. scopes are the reporting repository's level
// key and the levels that hold all; Mergepace's own runs only (no start ID:
// nothing is held).
func NewPlanHold(r Report, at time.Time, percent int, scopes []string) (PlanHold, bool) {
	if r.StartID == "" {
		return PlanHold{}, false
	}
	if percent < settings.MinPlanLimitPercent || percent > settings.MaxPlanLimitPercent {
		percent = settings.MinPlanLimitPercent
	}
	at = at.UTC()
	var h PlanHold
	for _, w := range r.Plan {
		if w.UsedPercent == nil || *w.UsedPercent < float64(percent) {
			continue
		}
		latest := at.Add(WindowLength(w.Window))
		until := latest
		if t, err := time.Parse(time.RFC3339, w.ResetsAt); err == nil && t.Before(latest) {
			until = t.UTC()
		}
		if until.After(at) && until.After(h.Until) {
			h.Window, h.Until = w.Window, until
		}
	}
	if h.Until.IsZero() {
		return PlanHold{}, false
	}
	h.Scopes = slices.Clone(scopes)
	return h, true
}

// PlanHeldUntil is until when a repository whose chain of level keys (its
// own included) is chain is held by holds at now; zero when it isn't.
func PlanHeldUntil(holds []PlanHold, chain []string, now time.Time) time.Time {
	var until time.Time
	for _, h := range holds {
		if !h.Until.After(now) || !slices.ContainsFunc(h.Scopes, func(s string) bool { return slices.Contains(chain, s) }) {
			continue
		}
		if h.Until.After(until) {
			until = h.Until
		}
	}
	return until
}
