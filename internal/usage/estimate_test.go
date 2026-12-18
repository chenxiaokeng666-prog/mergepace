package usage

import (
	"testing"
	"time"
)

var estNow = time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)

func estFeat() Features {
	return Features{Repo: "o/r", Project: "p", Organization: "o", Role: RoleBuilder, Tier: "standard", Area: "internal", Size: "1"}
}

// samplesOf makes n known samples of f, newest first one hour apart, using
// tokens(i) for sample i (0 is the newest).
func samplesOf(f Features, n int, tokens func(i int) float64) []Sample {
	out := make([]Sample, n)
	for i := range out {
		out[i] = Sample{Features: f, Tokens: tokens(i), At: estNow.Add(-time.Duration(i+1) * time.Hour), Known: true}
	}
	return out
}

func flat(v float64) func(int) float64 { return func(int) float64 { return v } }

func TestEstimateLadder(t *testing.T) {
	t.Parallel()
	f := estFeat()
	with := func(mod func(*Features)) Features { g := f; mod(&g); return g }
	tests := []struct {
		name    string
		samples []Sample
		group   int
		median  int64
	}{
		{"1 repo+area+size", samplesOf(f, 5, flat(100_000)), 1, 100_000},
		{"2 other size", samplesOf(with(func(g *Features) { g.Size = "4+" }), 5, flat(110_000)), 2, 110_000},
		{"3 other area", samplesOf(with(func(g *Features) { g.Area = "docs" }), 5, flat(120_000)), 3, 120_000},
		{"4 other repo, same project", samplesOf(with(func(g *Features) { g.Repo = "o/x" }), 5, flat(130_000)), 4, 130_000},
		{"5 other project, same org", samplesOf(with(func(g *Features) { g.Repo = "o/x"; g.Project = "q" }), 5, flat(140_000)), 5, 140_000},
		{"6 default: other org", samplesOf(with(func(g *Features) { g.Repo = "z/x"; g.Project = "q"; g.Organization = "z" }), 9, flat(1)), 6, 200_000},
		{"6 default: too few", samplesOf(f, 4, flat(1)), 6, 200_000},
		{"other role ignored", samplesOf(with(func(g *Features) { g.Role = RoleReview }), 9, flat(1)), 6, 200_000},
		{"other tier ignored", samplesOf(with(func(g *Features) { g.Tier = "light" }), 9, flat(1)), 6, 200_000},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := EstimateFor(f, tc.samples, estNow)
			if e.Group != tc.group || e.Median != tc.median {
				t.Fatalf("got group %d median %d, want group %d median %d", e.Group, e.Median, tc.group, tc.median)
			}
		})
	}
	t.Run("a closer group wins over a bigger one", func(t *testing.T) {
		t.Parallel()
		s := append(samplesOf(f, 5, flat(50_000)), samplesOf(with(func(g *Features) { g.Area = "docs" }), 50, flat(900_000))...)
		if e := EstimateFor(f, s, estNow); e.Group != 1 || e.Median != 50_000 {
			t.Fatalf("got %+v", e)
		}
	})
	t.Run("empty project and organization never match each other", func(t *testing.T) {
		t.Parallel()
		g := with(func(g *Features) { g.Project = ""; g.Organization = "" })
		other := with(func(x *Features) { x.Repo = "z/x"; x.Project = ""; x.Organization = "" })
		if e := EstimateFor(g, samplesOf(other, 9, flat(1)), estNow); e.Group != 6 {
			t.Fatalf("got group %d", e.Group)
		}
	})
}

func TestEstimateDefaults(t *testing.T) {
	t.Parallel()
	tests := []struct {
		role, tier string
		want       int64
	}{
		{RoleBuilder, "light", 60_000}, {RoleBuilder, "standard", 200_000}, {RoleBuilder, "strong", 500_000},
		{RoleBuilder, "odd", 500_000},
		{RoleFix, "standard", 80_000}, {RoleReview, "light", 80_000},
		{RoleMerger, "standard", 20_000}, {RoleSetup, "strong", 20_000},
	}
	for _, tc := range tests {
		e := EstimateFor(Features{Role: tc.role, Tier: tc.tier}, nil, estNow)
		if e.Median != tc.want || e.High != 2*tc.want || e.Confidence != ConfidenceGuess || e.Samples != 0 {
			t.Errorf("%s/%s: got %+v", tc.role, tc.tier, e)
		}
	}
}

func TestEstimateSamplesLeftOut(t *testing.T) {
	t.Parallel()
	f := estFeat()
	s := samplesOf(f, 5, flat(100_000))
	s[2].Known = false // a task with a run not known
	if e := EstimateFor(f, s, estNow); e.Group != 6 {
		t.Fatalf("an unknown sample must not count: %+v", e)
	}
	s = samplesOf(f, 5, flat(100_000))
	s[4].At = estNow.Add(-91 * 24 * time.Hour)
	if e := EstimateFor(f, s, estNow); e.Group != 6 {
		t.Fatalf("a sample over 90 days old must not count: %+v", e)
	}
	s[4].At = estNow.Add(-89 * 24 * time.Hour)
	if e := EstimateFor(f, s, estNow); e.Group != 1 {
		t.Fatalf("a sample under 90 days old counts: %+v", e)
	}
}

func TestEstimateCap500(t *testing.T) {
	t.Parallel()
	f := estFeat()
	// The newest 500 use 100k; 100 older ones use 10M and must not count.
	s := samplesOf(f, 600, func(i int) float64 {
		if i < 500 {
			return 100_000
		}
		return 10_000_000
	})
	e := EstimateFor(f, s, estNow)
	if e.Samples != 500 || e.Median != 100_000 || e.High != 100_000 {
		t.Fatalf("got %+v", e)
	}
}

func TestEstimatePercentiles(t *testing.T) {
	t.Parallel()
	f := estFeat()
	// 1k..11k: median 6k, p20 3k, p80 9k.
	e := EstimateFor(f, samplesOf(f, 11, func(i int) float64 { return float64(i+1) * 1000 }), estNow)
	if e.Median != 6000 || e.Low != 3000 || e.High != 9000 || e.Samples != 11 {
		t.Fatalf("got %+v", e)
	}
}

func TestEstimateConfidence(t *testing.T) {
	t.Parallel()
	f := estFeat()
	other := f
	other.Size = "4+"
	far := f
	far.Area = "docs"
	// spread(n, lo, hi): n samples, the lower fifth lo and the rest hi.
	spread := func(ft Features, n int, lo, hi float64) []Sample {
		return samplesOf(ft, n, func(i int) float64 {
			if i < n/2 {
				return lo
			}
			return hi
		})
	}
	tests := []struct {
		name    string
		samples []Sample
		want    string
	}{
		{"good: group 1, 20, narrow", spread(f, 20, 100_000, 300_000), ConfidenceGood},
		{"good: group 2, 20, narrow", spread(other, 20, 100_000, 100_000), ConfidenceGood},
		{"fair: wider than 3x", spread(f, 20, 100_000, 300_001), ConfidenceFair},
		{"fair: 19 samples", spread(f, 19, 100_000, 100_000), ConfidenceFair},
		{"fair: group 3 even with 20", spread(far, 20, 100_000, 100_000), ConfidenceFair},
		{"fair: 5 samples", spread(f, 5, 1, 1), ConfidenceFair},
		{"a guess: none", nil, ConfidenceGuess},
	}
	for _, tc := range tests {
		if e := EstimateFor(f, tc.samples, estNow); e.Confidence != tc.want {
			t.Errorf("%s: got %q (%+v), want %q", tc.name, e.Confidence, e, tc.want)
		}
	}
}

func TestEstimateSentence(t *testing.T) {
	t.Parallel()
	f := estFeat()
	e := EstimateFor(f, samplesOf(f, 14, func(i int) float64 {
		return []float64{80_000, 120_000, 200_000}[i%3] // p20, median, p80 land on these
	}), estNow)
	e.Median, e.Low, e.High = 120_000, 80_000, 200_000
	if got, want := e.Sentence("tasks"), "about 120k tokens (usually 80k to 200k, from 14 similar tasks)"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got, want := EstimateFor(f, nil, estNow).Sentence("tasks"), "about 200k tokens (a guess: no history yet)"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	r := Estimate{Median: 1_200_000, Low: 900, High: 2_000_000, Samples: 6, Confidence: ConfidenceFair}
	if got, want := r.Sentence("reviews"), "about 1.2M tokens (usually 900 to 2M, from 6 similar reviews)"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestShort(t *testing.T) {
	t.Parallel()
	for n, want := range map[int64]string{0: "0", 999: "999", 1000: "1k", 12_400: "12k", 12_600: "13k", 999_499: "999k", 999_500: "1M", 1_000_000: "1M", 1_240_000: "1.2M", 1_260_000: "1.3M"} {
		if got := Short(n); got != want {
			t.Errorf("Short(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestAreaAndSizes(t *testing.T) {
	t.Parallel()
	areas := []struct {
		paths []string
		want  string
	}{
		{[]string{"internal/usage/a.go", "internal/usage/b.go"}, "internal"},
		{[]string{"internal/usage/a.go", "docs/x.md"}, "several"},
		{[]string{"cmd/mergepace/main.go"}, "cmd"},
		{[]string{"README.md"}, ""},
		{[]string{"README.md", "internal/a.go"}, "several"},
		{nil, "several"},
	}
	for _, tc := range areas {
		if got := Area(tc.paths); got != tc.want {
			t.Errorf("Area(%v) = %q, want %q", tc.paths, got, tc.want)
		}
	}
	for n, want := range map[int]string{0: "1", 1: "1", 2: "2-3", 3: "2-3", 4: "4+", 40: "4+"} {
		if got := TaskSize(n); got != want {
			t.Errorf("TaskSize(%d) = %q, want %q", n, got, want)
		}
	}
	for n, want := range map[int]string{0: "50", 50: "50", 51: "300", 300: "300", 301: "1000", 1000: "1000", 1001: "more"} {
		if got := LinesSize(n); got != want {
			t.Errorf("LinesSize(%d) = %q, want %q", n, got, want)
		}
	}
}
