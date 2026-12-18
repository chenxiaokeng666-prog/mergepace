package usage

import "testing"

func TestAccuracy(t *testing.T) {
	t.Parallel()
	o := func(tier string, med, lo, hi, act int64) Outcome {
		return Outcome{Tier: tier, Median: med, Low: lo, High: hi, Actual: act}
	}
	tests := []struct {
		name    string
		in      []Outcome
		tiers   []string
		inRange []int
		tasks   []int
		ratio   []float64
		say     []string
	}{
		{name: "none"},
		{
			name:    "in and out of range, ordered by tier",
			in:      []Outcome{o("strong", 100, 80, 200, 100), o("light", 100, 80, 200, 300), o("light", 100, 80, 200, 80), o("light", 100, 80, 200, 200), o("light", 100, 80, 200, 79)},
			tiers:   []string{"light", "strong"},
			tasks:   []int{4, 1},
			inRange: []int{2, 1},
			ratio:   []float64{1.6475, 1},
			say: []string{
				"Estimates were in range for 2 of 4 tasks; actual usage was 1.6 times the estimate on average",
				"Estimates were in range for 1 of 1 tasks; actual usage was 1.0 times the estimate on average",
			},
		},
		{
			name:    "negative actual left out, zero median has no ratio",
			in:      []Outcome{o("standard", 0, 0, 0, 0), o("standard", 10, 5, 20, -1)},
			tiers:   []string{"standard"},
			tasks:   []int{1},
			inRange: []int{1},
			ratio:   []float64{0},
			say:     []string{"Estimates were in range for 1 of 1 tasks"},
		},
	}
	for _, tc := range tests {
		got := Accuracy(tc.in)
		if len(got) != len(tc.tiers) {
			t.Fatalf("%s: got %d tiers, want %d", tc.name, len(got), len(tc.tiers))
		}
		for i, g := range got {
			if g.Tier != tc.tiers[i] || g.Tasks != tc.tasks[i] || g.InRange != tc.inRange[i] || g.Ratio < tc.ratio[i]-0.001 || g.Ratio > tc.ratio[i]+0.001 {
				t.Errorf("%s[%d]: got %+v", tc.name, i, g)
			}
			if s := g.Sentence(); s != tc.say[i] {
				t.Errorf("%s[%d]: sentence %q, want %q", tc.name, i, s, tc.say[i])
			}
		}
	}
	if s := (TierAccuracy{}).Sentence(); s != "" {
		t.Errorf("empty sentence = %q", s)
	}
}
