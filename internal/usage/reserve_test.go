package usage

import (
	"math"
	"slices"
	"testing"
	"time"
)

func TestCountedAndAdded(t *testing.T) {
	t.Parallel()
	if got := Counted([]float64{10, 40, 30, -5}); got != 40 {
		t.Errorf("Counted = %v, want the largest total", got)
	}
	if got := Counted(nil); got != 0 {
		t.Errorf("Counted of nothing = %v", got)
	}
	for _, c := range []struct {
		before, total, cap float64
		own, shared        float64
	}{
		{0, 60, NoCap, 60, 60},
		{60, 60, NoCap, 0, 0},  // a repeated snapshot adds nothing
		{60, 40, NoCap, 0, 0},  // nor does a lower one
		{60, 130, 100, 70, 40}, // shared stops at the cap
		{130, 260, 100, 130, 0},
		{0, 50, 0, 50, 50}, // a cap of 0 isn't known: everything counts
	} {
		own, shared := Added(c.before, c.total, c.cap)
		if own != c.own || shared != c.shared {
			t.Errorf("Added(%v, %v, %v) = %v, %v; want %v, %v", c.before, c.total, c.cap, own, shared, c.own, c.shared)
		}
	}
	own, shared := Contributions([]float64{100, 200, 250}, 220)
	if !slices.Equal(own, []float64{100, 100, 50}) || !slices.Equal(shared, []float64{100, 100, 20}) {
		t.Errorf("Contributions = %v, %v", own, shared)
	}
	own, _ = Contributions([]float64{100, 250}, NoCap)
	if !slices.Equal(own, []float64{100, 150}) {
		t.Errorf("Contributions without the middle report = %v", own)
	}
}

func TestFillAndUnfill(t *testing.T) {
	t.Parallel()
	held := []Held{{HighEnd: 100, Used: 20}, {HighEnd: 50}, {HighEnd: 30, Used: 40}}
	used, above := Fill(held, 120)
	if !slices.Equal(used, []float64{100, 40, 40}) || above != 0 {
		t.Errorf("Fill 120 = %v, above %v", used, above)
	}
	used, above = Fill(held, 200)
	if !slices.Equal(used, []float64{100, 50, 40}) || above != 70 {
		t.Errorf("Fill 200 = %v, above %v (an overfilled reservation takes nothing)", used, above)
	}
	if used, above = Fill(held, -5); !slices.Equal(used, []float64{20, 0, 40}) || above != 0 {
		t.Errorf("Fill of a negative amount changed something: %v, %v", used, above)
	}
	if got := Unfill([]Held{{HighEnd: 100, Used: 100}, {HighEnd: 50, Used: 30}}, 50); !slices.Equal(got, []float64{80, 0}) {
		t.Errorf("Unfill = %v, want the newest first", got)
	}
	if got := Unfill([]Held{{HighEnd: 100, Used: 10}}, 50); !slices.Equal(got, []float64{0}) {
		t.Errorf("Unfill past 0 = %v", got)
	}
}

func TestRunCap(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		limit    int64
		twice    bool
		reserved float64
		want     float64
	}{
		{100, false, 0, 100},
		{100, true, 500, 100},
		{0, true, 40, 80},
		{0, true, 0, NoCap},
		{0, false, 40, NoCap},
		{-1, true, 10, 20}, // off counts as not set
	} {
		if got := RunCap(c.limit, c.twice, c.reserved); got != c.want {
			t.Errorf("RunCap(%d, %v, %v) = %v, want %v", c.limit, c.twice, c.reserved, got, c.want)
		}
	}
}

func TestBucketStart(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 11, 18, 10, 19, 59, 0, time.FixedZone("x", 3600))
	if got := BucketStart(at); !got.Equal(time.Date(2026, 11, 18, 9, 10, 0, 0, time.UTC)) || got.Location() != time.UTC {
		t.Errorf("BucketStart = %v", got)
	}
}

func TestFitsAllAddsUp(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC)
	repo := State(ChainBudget{Level: "acme/app", Budget: rolling(100, 5), Own: true}, nil, nil, nil, now)
	org := State(ChainBudget{Level: "org", Budget: rolling(100, 5)}, nil, nil, []Reservation{{Tier: "strong", Open: 50}}, now)
	checks := []Check{{State: repo, Own: true}, {State: org}}

	// Each want is counted before the next: 40 + 40 fits the repository's
	// 85 for new work, a third 40 doesn't.
	if _, _, ok := FitsAll(checks, []Want{{Amount: 40, In: InRepo}, {Amount: 40, In: InRepo}}, now); !ok {
		t.Error("two wants of 40 should fit 85")
	}
	h, i, ok := FitsAll(checks, []Want{{Amount: 40, In: InRepo}, {Amount: 40, In: InRepo}, {Amount: 40, In: InRepo}}, now)
	if ok || i != 2 || h.Why != WhyUsageBudget || h.Budget.Level != "acme/app" {
		t.Errorf("third want: hold %+v at %d, ok %v; want usage_budget on the repository at 2", h, i, ok)
	}
	// An agent that polls never counts in the shared budget; a run does.
	if _, _, ok := FitsAll(checks, []Want{{Amount: 60, In: InRepo}}, now); !ok {
		t.Error("a want in the repository only shouldn't see the organization's budget")
	}
	if h, _, ok := FitsAll(checks, []Want{{Amount: 60}}, now); ok || h.Budget.Level != "org" {
		t.Errorf("a run's want: hold %+v, ok %v; want held by the organization", h, ok)
	}
	if h, _, ok := FitsAll(checks, []Want{{Amount: 60, In: InShared}}, now); ok || h.Budget.Level != "org" {
		t.Errorf("a shared-only want: hold %+v, ok %v; want held by the organization", h, ok)
	}
	// Only finishing work may use the reserve.
	if _, _, ok := FitsAll(checks, []Want{{Amount: 45, Finishing: true}}, now); !ok {
		t.Error("finishing work should fit the reserve: 50 + 45 ≤ 100")
	}
	if _, _, ok := FitsAll(checks, []Want{{Amount: 45}}, now); ok {
		t.Error("new work shouldn't fit the reserve: 50 + 45 > 85")
	}
	if checks[1].State.Counted != 50 || checks[0].State.Counted != 0 {
		t.Errorf("FitsAll changed its checks: %+v", checks)
	}
}

func TestFitsAllSpreadLine(t *testing.T) {
	t.Parallel()
	// An hour into a weekly window that resets on Monday at 00:00: new
	// work has about 20% of the amount under the spread line.
	now := time.Date(2026, 11, 16, 1, 0, 0, 0, time.UTC)
	s := State(ChainBudget{Budget: weekly(1000, "mon", "00:00"), Own: true}, nil, nil, nil, now)
	checks := []Check{{State: s, Own: true}}
	if h, _, ok := FitsAll(checks, []Want{{Amount: 150}, {Amount: 150}}, now); ok || h.Why != WhyUsagePace {
		t.Errorf("300 of new work an hour into the week: hold %+v, ok %v; want usage_pace", h, ok)
	}
	if _, _, ok := FitsAll(checks, []Want{{Amount: 150, Finishing: true}, {Amount: 150, Finishing: true}}, now); !ok {
		t.Error("finishing work isn't spread")
	}
}

func TestCeil(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		in   float64
		want int64
	}{{0, 0}, {-3, 0}, {0.2, 1}, {41, 41}, {41.01, 42}, {math.NaN(), math.MaxInt64}, {math.Inf(1), math.MaxInt64}, {1e30, math.MaxInt64}} {
		if got := Ceil(c.in); got != c.want {
			t.Errorf("Ceil(%v) = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestRunEnded(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 11, 18, 9, 0, 0, 0, time.UTC)
	at := func(m int) time.Time { return start.Add(time.Duration(m) * time.Minute) }
	for _, c := range []struct {
		name         string
		a            RunActivity
		now          time.Time
		ended, never bool
	}{
		{"never called in, young", RunActivity{Started: start}, at(9), false, true},
		{"never called in: not working at 10 minutes", RunActivity{Started: start}, at(10), true, true},
		{"holds a claim, quiet for hours", RunActivity{Started: start, LastCall: at(1), OpenClaims: 1}, at(600), false, false},
		{"claim ended 29 minutes ago", RunActivity{Started: start, LastCall: at(20), LastClaimEnd: at(20)}, at(49), false, false},
		{"claim ended 30 minutes ago, no call since", RunActivity{Started: start, LastCall: at(20), LastClaimEnd: at(20)}, at(50), true, false},
		{"called after its claim ended", RunActivity{Started: start, LastCall: at(25), LastClaimEnd: at(20)}, at(60), false, false},
		{"3 hours after its last call", RunActivity{Started: start, LastCall: at(25), LastClaimEnd: at(20)}, at(25 + 180), true, false},
		{"reviewer, no claim, 2h59 after its call", RunActivity{Started: start, LastCall: at(5)}, at(5 + 179), false, false},
		{"reviewer, no claim, 3 hours after its call", RunActivity{Started: start, LastCall: at(5)}, at(5 + 180), true, false},
		{"not started yet", RunActivity{Started: start}, start.Add(-time.Minute), false, false},
		{"start not known", RunActivity{}, at(600), false, false},
	} {
		ended, never := RunEnded(c.a, c.now)
		if ended != c.ended || (ended && never != c.never) {
			t.Errorf("%s: RunEnded = %v, %v; want %v, %v", c.name, ended, never, c.ended, c.never)
		}
	}
}

func TestAssumed(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ high, reported, want float64 }{
		{300, 0, 300},
		{300, 120, 180},
		{300, 400, 0}, // never below 0
		{300, -5, 300},
		{math.NaN(), 0, math.MaxFloat64}, // not known: the strictest
	} {
		if got := Assumed(c.high, c.reported); got != c.want {
			t.Errorf("Assumed(%v, %v) = %v, want %v", c.high, c.reported, got, c.want)
		}
	}
}
