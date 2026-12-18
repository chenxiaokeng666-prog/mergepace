package usage

import (
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/settings"
)

// budgetNow is the fixed clock: Wednesday 18 November 2026, 12:00 UTC.
var budgetNow = time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)

func at(s string) time.Time {
	t, err := time.Parse("2006-01-02 15:04", s)
	if err != nil {
		panic(err)
	}
	return t
}

func boolp(b bool) *bool { return &b }
func intp(n int) *int    { return &n }

func rolling(amount int64, hours int) settings.Budget {
	return settings.Budget{Amount: amount, Window: settings.WindowRolling, Hours: hours}
}

func daily(amount int64, clock string) settings.Budget {
	return settings.Budget{Amount: amount, Window: settings.WindowFixed, Every: settings.EveryDay, At: clock}
}

func weekly(amount int64, day, clock string) settings.Budget {
	return settings.Budget{Amount: amount, Window: settings.WindowFixed, Every: settings.EveryWeek, Day: day, At: clock}
}

func TestStateWindows(t *testing.T) {
	t.Parallel()
	buckets := []Bucket{
		{Start: at("2026-11-11 11:50"), Usage: 1},       // 7 days ago: outside every window
		{Start: at("2026-11-16 08:50"), Usage: 10},      // Monday, before the weekly reset
		{Start: at("2026-11-16 09:00"), Usage: 100},     // Monday, at the weekly reset
		{Start: at("2026-11-18 06:50"), Usage: 1_000},   // ends at 07:00: just out of a 5-hour window
		{Start: at("2026-11-18 07:00"), Usage: 10_000},  // in a 5-hour window
		{Start: at("2026-11-18 08:55"), Usage: 100_000}, // straddles a 09:00 reset: counts
		{Start: at("2026-11-18 11:50"), Usage: 0},
		{Start: at("2026-11-18 11:50"), Usage: -5},
	}
	assumed := []Bucket{{Start: at("2026-11-18 11:00"), Usage: 7}}
	open := []Reservation{{Tier: "strong", Open: 20}, {Tier: "light", Open: -3}}

	cases := []struct {
		name     string
		budget   settings.Budget
		leftover bool
		now      time.Time
		counted  int64
		pace     int64
		freesAt  time.Time
	}{
		{name: "rolling 5 hours", budget: rolling(1_000_000, 5), now: budgetNow,
			counted: 10_000 + 100_000 + 7 + 20, pace: -1,
			freesAt: at("2026-11-18 12:10")}, // under the line: when the 07:00 bucket leaves
		{name: "rolling 168 hours", budget: rolling(1_000_000, 168), now: budgetNow,
			counted: 10 + 100 + 1_000 + 10_000 + 100_000 + 7 + 20, pace: -1,
			freesAt: at("2026-11-23 09:00")},
		{name: "fixed daily, not spread", budget: daily(1_000_000, "09:00"), now: budgetNow,
			counted: 100_000 + 7 + 20, pace: -1, freesAt: at("2026-11-19 09:00")},
		{name: "fixed daily, spread", budget: func() settings.Budget {
			b := daily(2_400_000, "09:00")
			b.Spread = boolp(true)
			return b
		}(), now: budgetNow,
			// 3 of 24 hours: 300,000 + 480,000 − counted.
			counted: 100_027, pace: 300_000 + 480_000 - 100_027, freesAt: at("2026-11-19 09:00")},
		{name: "fixed weekly, spread by default", budget: weekly(1_680_000, "mon", "09:00"), now: budgetNow,
			// 51 of 168 hours: 510,000 + 336,000 − counted.
			counted: 100 + 1_000 + 10_000 + 100_000 + 7 + 20, pace: 510_000 + 336_000 - 111_127,
			freesAt: at("2026-11-23 09:00")},
		{name: "weekly, last hour without use what's left", budget: weekly(1_680_000, "mon", "09:00"),
			// 167.5 of 168 hours: 1,675,000 + 336,000 − counted.
			now: at("2026-11-23 08:30"), counted: 111_127, pace: 1_675_000 + 336_000 - 111_127,
			freesAt: at("2026-11-23 09:00")},
		{name: "weekly, last hour with use what's left", budget: weekly(1_680_000, "mon", "09:00"), leftover: true,
			now: at("2026-11-23 08:30"), counted: 111_127, pace: -1, freesAt: at("2026-11-23 09:00")},
		{name: "weekly, just before the last hour with use what's left", budget: weekly(1_680_000, "mon", "09:00"), leftover: true,
			// 166h59m of 168 hours: 1,669,833 (rounded down) + 336,000 − counted.
			now: at("2026-11-23 07:59"), counted: 111_127, pace: 1_669_833 + 336_000 - 111_127, freesAt: at("2026-11-23 09:00")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := State(ChainBudget{Budget: c.budget, Own: true, UseLeftover: c.leftover}, buckets, assumed, open, c.now)
			if s.Counted != c.counted {
				t.Errorf("Counted = %d, want %d", s.Counted, c.counted)
			}
			if s.PaceRoom != c.pace {
				t.Errorf("PaceRoom = %d, want %d", s.PaceRoom, c.pace)
			}
			if !s.FreesAt.Equal(c.freesAt) {
				t.Errorf("FreesAt = %v, want %v", s.FreesAt, c.freesAt)
			}
			if want := c.budget.Amount * 15 / 100; s.Reserve != want {
				t.Errorf("Reserve = %d, want %d", s.Reserve, want)
			}
		})
	}
}

func TestStateRollingFreesAt(t *testing.T) {
	t.Parallel()
	// 1M every 5 hours, reserve 150k: new work has room up to 850k.
	buckets := []Bucket{
		{Start: at("2026-11-18 07:30"), Usage: 300_000}, // leaves 12:40
		{Start: at("2026-11-18 08:00"), Usage: 300_000}, // leaves 13:10
		{Start: at("2026-11-18 11:00"), Usage: 300_000}, // leaves 16:10
	}
	s := State(ChainBudget{Budget: rolling(1_000_000, 5), Own: true}, buckets, nil, []Reservation{{Open: 50_000}}, budgetNow)
	if s.Counted != 950_000 {
		t.Fatalf("Counted = %d, want 950000", s.Counted)
	}
	// 100k must leave: the first bucket is enough.
	if want := at("2026-11-18 12:40"); !s.FreesAt.Equal(want) {
		t.Errorf("FreesAt = %v, want %v", s.FreesAt, want)
	}
	// A 400k task needs 500k to leave: both of the first two buckets.
	h, ok := Fits([]BudgetState{s}, "standard", 400_000, true, budgetNow)
	if ok || h.Why != WhyUsageBudget || !h.Until.Equal(at("2026-11-18 13:10")) {
		t.Errorf("Fits(400k) = %+v, %v; want usage_budget until 13:10", h, ok)
	}
	// Reservations never leave: a full budget of reservations has no FreesAt,
	// and work that only fits once they end isn't in sight.
	r := State(ChainBudget{Budget: rolling(1_000_000, 5), Own: true}, nil, nil, []Reservation{{Open: 900_000}}, budgetNow)
	if !r.FreesAt.IsZero() {
		t.Errorf("FreesAt with only reservations = %v, want zero", r.FreesAt)
	}
	if h, ok := Fits([]BudgetState{r}, "", 10_000, true, budgetNow); ok || !h.Until.IsZero() {
		t.Errorf("Fits over reservations = %+v, %v; want held, not in sight", h, ok)
	}
}

func TestFitsReserveAndSpread(t *testing.T) {
	t.Parallel()
	roll := State(ChainBudget{Budget: rolling(1_000_000, 5), Own: true},
		[]Bucket{{Start: at("2026-11-18 11:00"), Usage: 840_000}}, nil, nil, budgetNow)
	week := State(ChainBudget{Budget: weekly(1_680_000, "mon", "09:00"), Own: true},
		[]Bucket{{Start: at("2026-11-17 10:00"), Usage: 800_000}}, nil, nil, budgetNow)
	// PaceRoom is 846,000 − 800,000.
	if week.PaceRoom != 46_000 {
		t.Fatalf("weekly PaceRoom = %d, want 46000", week.PaceRoom)
	}
	cases := []struct {
		name     string
		state    BudgetState
		estimate int64
		newWork  bool
		ok       bool
		why      string
		until    time.Time
	}{
		{"new work under the reserve line", roll, 10_000, true, true, "", time.Time{}},
		{"new work into the reserve", roll, 20_000, true, false, WhyUsageBudget, at("2026-11-18 16:10")},
		{"finishing work may use the reserve", roll, 160_000, false, true, "", time.Time{}},
		{"finishing work over the amount", roll, 170_000, false, false, WhyUsageBudget, at("2026-11-18 16:10")},
		{"negative estimate counts as nothing", roll, -500_000, true, true, "", time.Time{}},
		{"new work under the spread line", week, 46_000, true, true, "", time.Time{}},
		// 800k + 100k − 336k = 564k of 1.68M: 56.4 of 168 hours after Monday 09:00.
		{"new work over the spread line", week, 100_000, true, false, WhyUsagePace, at("2026-11-18 17:24")},
		{"finishing work isn't spread", week, 100_000, false, true, "", time.Time{}},
		// 800k + 1.4M is over the reserve line (1,428,000) this week; next
		// week 1.4M fits, under the spread line once 1.4M − 336k is: 106.4
		// hours in.
		{"new work that waits for the next week", week, 1_400_000, true, false, WhyUsageBudget, at("2026-11-27 19:24")},
		{"new work bigger than the reserve line: not in sight", week, 1_500_000, true, false, WhyUsageBudget, time.Time{}},
		{"bigger than the budget leaves: not in sight", week, 1_500_000_000, false, false, WhyUsageBudget, time.Time{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h, ok := Fits([]BudgetState{c.state}, "standard", c.estimate, c.newWork, budgetNow)
			if ok != c.ok || h.Why != c.why || !h.Until.Equal(c.until) {
				t.Errorf("Fits = %v, %q until %v; want %v, %q until %v", ok, h.Why, h.Until, c.ok, c.why, c.until)
			}
		})
	}
}

func TestFitsTiers(t *testing.T) {
	t.Parallel()
	strong := settings.Budget{Amount: 100_000, Window: settings.WindowRolling, Hours: 5, Tier: "strong"}
	buckets := []Bucket{
		{Start: at("2026-11-18 11:00"), Tier: "strong", Usage: 50_000},
		{Start: at("2026-11-18 11:00"), Tier: "light", Usage: 900_000},
		{Start: at("2026-11-18 11:00"), Tier: "mystery", Usage: 30_000}, // unknown: counts everywhere
	}
	open := []Reservation{{Tier: "light", Open: 900_000}, {Tier: "strong", Open: 1_000}, {Tier: "", Open: 2_000}}
	s := State(ChainBudget{Budget: strong, Own: true}, buckets, nil, open, budgetNow)
	if s.Tier != "strong" || s.Counted != 50_000+30_000+1_000+2_000 {
		t.Fatalf("strong budget: tier %q counted %d, want strong and 83000", s.Tier, s.Counted)
	}
	cases := []struct {
		tier string
		ok   bool
	}{
		{"strong", false}, // 83k + 10k over 85k
		{"light", true},   // a light task doesn't touch a strong budget
		{"standard", true},
		{"", false}, // a tier we can't read must fit every budget
		{"mystery", false},
	}
	for _, c := range cases {
		if _, ok := Fits([]BudgetState{s}, c.tier, 10_000, true, budgetNow); ok != c.ok {
			t.Errorf("Fits(tier %q) = %v, want %v", c.tier, ok, c.ok)
		}
	}
	// A budget whose tier can't be read counts all work.
	odd := strong
	odd.Tier = "huge"
	if s := State(ChainBudget{Budget: odd, Own: true}, buckets, nil, open, budgetNow); s.Tier != "" || s.Counted != 980_000+903_000 {
		t.Errorf("unknown budget tier: tier %q counted %d, want all work", s.Tier, s.Counted)
	}
	if got := WorkTier("strong", "light"); got != "strong" {
		t.Errorf("WorkTier(launcher strong, task light) = %q, want strong", got)
	}
	if got := WorkTier("", "light"); got != "light" {
		t.Errorf("WorkTier(polling, task light) = %q, want light", got)
	}
}

func TestFitsEveryBudget(t *testing.T) {
	t.Parallel()
	roomy := State(ChainBudget{Level: "repo:1", Budget: rolling(10_000_000, 5), Own: true}, nil, nil, nil, budgetNow)
	tight := State(ChainBudget{Level: "org:1", Budget: rolling(1_000_000, 5)},
		[]Bucket{{Start: at("2026-11-18 11:00"), Usage: 840_000}}, nil, nil, budgetNow)
	stuck := State(ChainBudget{Level: "project:1", Budget: rolling(1_000_000, 5)}, nil, nil,
		[]Reservation{{Open: 990_000}}, budgetNow)
	if _, ok := Fits(nil, "", 1_000, true, budgetNow); !ok {
		t.Error("no budgets: work should fit")
	}
	h, ok := Fits([]BudgetState{roomy, tight}, "", 50_000, true, budgetNow)
	if ok || h.Budget.Level != "org:1" || !h.Until.Equal(at("2026-11-18 16:10")) {
		t.Errorf("Fits = %+v, %v; want held by org:1 until 16:10", h, ok)
	}
	// The one not in sight wins over one that frees at a time.
	h, ok = Fits([]BudgetState{tight, stuck, roomy}, "", 50_000, true, budgetNow)
	if ok || h.Budget.Level != "project:1" || !h.Until.IsZero() {
		t.Errorf("Fits = %+v, %v; want held by project:1, not in sight", h, ok)
	}
}

func TestStateVisible(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		own, sees bool
		want      bool
	}{
		{"the repository's own budget", true, false, true},
		{"shared, seen by someone who sees the whole level", false, true, true},
		{"shared, for an agent or someone who doesn't see the whole level", false, false, false},
	}
	for _, c := range cases {
		s := State(ChainBudget{Level: "org:1", Budget: rolling(1_000_000, 5), Own: c.own, SeesLevel: c.sees}, nil, nil, nil, budgetNow)
		if s.Visible != c.want {
			t.Errorf("%s: Visible = %v, want %v", c.name, s.Visible, c.want)
		}
	}
}

func TestStateUnreadable(t *testing.T) {
	t.Parallel()
	// Anything that can't be read counts as the longest rolling window
	// (it counts the most usage) and the reserve never goes below 0.
	old := []Bucket{{Start: at("2026-11-12 12:00"), Usage: 5}}
	for _, b := range []settings.Budget{
		{Amount: 1_000_000, Window: "monthly"},
		{Amount: 1_000_000, Window: settings.WindowRolling, Hours: 0},
		{Amount: 1_000_000, Window: settings.WindowRolling, Hours: 500},
		{Amount: 1_000_000, Window: settings.WindowFixed, Every: settings.EveryDay, At: "9am"},
		{Amount: 1_000_000, Window: settings.WindowFixed, Every: settings.EveryDay, At: "+9:00"},
		{Amount: 1_000_000, Window: settings.WindowFixed, Every: settings.EveryWeek, Day: "someday", At: "09:00"},
		{Amount: 1_000_000, Window: settings.WindowFixed, Every: "monthly", At: "09:00"},
	} {
		s := State(ChainBudget{Budget: b, Own: true}, old, nil, nil, budgetNow)
		if s.Counted != 5 || s.PaceRoom != -1 {
			t.Errorf("%+v: Counted %d PaceRoom %d, want 5 and -1", b, s.Counted, s.PaceRoom)
		}
	}
	neg := rolling(1_000_000, 5)
	neg.Reserve = intp(-10)
	if s := State(ChainBudget{Budget: neg}, nil, nil, nil, budgetNow); s.Reserve != 150_000 {
		t.Errorf("negative reserve: %d, want the default 150000", s.Reserve)
	}
	// A rolling budget with spread turned on (refused by the settings) still
	// isn't spread: a rolling window has no start to spread from.
	sp := rolling(1_000_000, 24)
	sp.Spread = boolp(true)
	if s := State(ChainBudget{Budget: sp}, nil, nil, nil, budgetNow); s.PaceRoom != -1 {
		t.Errorf("rolling with spread: PaceRoom %d, want -1", s.PaceRoom)
	}
	if s := State(ChainBudget{Budget: rolling(1_000_000, 5)}, nil, nil, nil, budgetNow); s.Name != "every 5 hours" {
		t.Errorf("Name = %q, want every 5 hours", s.Name)
	}
}

func TestMaxBuckets(t *testing.T) {
	t.Parallel()
	if MaxBuckets != 1_008 {
		t.Errorf("MaxBuckets = %d, want 1008", MaxBuckets)
	}
}

func TestPlanHold(t *testing.T) {
	t.Parallel()
	pct := func(f float64) *float64 { return &f }
	recv := budgetNow
	cases := []struct {
		name    string
		report  Report
		percent int
		ok      bool
		until   time.Time
	}{
		{"at the limit", Report{StartID: "s-1", Plan: []PlanWindow{{Window: FiveHourWindow, UsedPercent: pct(95), ResetsAt: "2026-11-18T14:20:00Z"}}},
			95, true, at("2026-11-18 14:20")},
		{"below the limit", Report{StartID: "s-1", Plan: []PlanWindow{{Window: FiveHourWindow, UsedPercent: pct(94.9), ResetsAt: "2026-11-18T14:20:00Z"}}},
			95, false, time.Time{}},
		{"no start ID", Report{Plan: []PlanWindow{{Window: FiveHourWindow, UsedPercent: pct(100), ResetsAt: "2026-11-18T14:20:00Z"}}},
			95, false, time.Time{}},
		{"resets_at clamped to the window's length", Report{StartID: "s-1", Plan: []PlanWindow{{Window: FiveHourWindow, UsedPercent: pct(99), ResetsAt: "2026-11-19T12:00:00Z"}}},
			95, true, at("2026-11-18 17:00")},
		{"no resets_at: the whole window", Report{StartID: "s-1", Plan: []PlanWindow{{Window: FiveHourWindow, UsedPercent: pct(99)}}},
			95, true, at("2026-11-18 17:00")},
		{"already reset", Report{StartID: "s-1", Plan: []PlanWindow{{Window: FiveHourWindow, UsedPercent: pct(99), ResetsAt: "2026-11-18T11:00:00Z"}}},
			95, false, time.Time{}},
		{"the latest window at the limit", Report{StartID: "s-1", Plan: []PlanWindow{
			{Window: FiveHourWindow, UsedPercent: pct(96), ResetsAt: "2026-11-18T14:20:00Z"},
			{Window: "weekly", UsedPercent: pct(97), ResetsAt: "2026-11-20T09:00:00Z"},
			{Window: "other", UsedPercent: pct(50), ResetsAt: "2026-11-24T09:00:00Z"},
		}}, 95, true, at("2026-11-20 09:00")},
		{"a percent that can't be right counts as the strictest", Report{StartID: "s-1", Plan: []PlanWindow{{Window: FiveHourWindow, UsedPercent: pct(2), ResetsAt: "2026-11-18T14:20:00Z"}}},
			250, true, at("2026-11-18 14:20")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h, ok := NewPlanHold(c.report, recv, c.percent, []string{"repo:1"})
			if ok != c.ok || !h.Until.Equal(c.until) {
				t.Errorf("NewPlanHold = %+v, %v; want %v until %v", h, ok, c.ok, c.until)
			}
		})
	}

	// A hold reaches the reporting repository, and the levels that hold all.
	r := Report{StartID: "s-1", Plan: []PlanWindow{{Window: FiveHourWindow, UsedPercent: pct(99), ResetsAt: "2026-11-18T14:20:00Z"}}}
	h1, _ := NewPlanHold(r, recv, 95, []string{"repo:1"})
	h2, _ := NewPlanHold(r, recv, 95, []string{"repo:2", "org:9"})
	holds := []PlanHold{h1, h2}
	chains := []struct {
		name  string
		chain []string
		until time.Time
	}{
		{"the reporting repository", []string{"", "org:8", "repo:1"}, at("2026-11-18 14:20")},
		{"a repository of an organization that holds all", []string{"", "org:9", "project:3", "repo:3"}, at("2026-11-18 14:20")},
		{"another repository", []string{"", "org:8", "repo:4"}, time.Time{}},
	}
	for _, c := range chains {
		if got := PlanHeldUntil(holds, c.chain, budgetNow); !got.Equal(c.until) {
			t.Errorf("%s: PlanHeldUntil = %v, want %v", c.name, got, c.until)
		}
	}
	if got := PlanHeldUntil(holds, []string{"repo:1"}, at("2026-11-18 14:20")); !got.IsZero() {
		t.Errorf("after the reset: PlanHeldUntil = %v, want zero", got)
	}
}
