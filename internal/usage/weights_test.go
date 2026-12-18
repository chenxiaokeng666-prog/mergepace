package usage

import (
	"testing"

	"github.com/mergepace/mergepace/internal/config"
)

func f(v float64) *float64 { return &v }

func TestWeightsForWithoutTheSection(t *testing.T) {
	want := Weights{Read: 1, CacheWrite: 1.25, CacheRead: 0.1, Written: 5, Reasoning: 5}
	for _, source := range []string{"", "default", "some-agent"} {
		if got := WeightsFor(source, config.Default()); got != want {
			t.Errorf("%q: got %+v, want the design's defaults %+v", source, got, want)
		}
	}
}

func TestWeightsForPicksTheRow(t *testing.T) {
	cfg := config.Default()
	cfg.Usage.Weights = map[string]config.UsageWeights{
		config.DefaultSource: {Written: f(4), CacheRead: f(0.2)},
		"agent-b":            {Reasoning: f(0), CacheRead: f(0.25)},
	}
	cases := []struct {
		source string
		want   Weights
	}{
		// The source's own row, then the default row, then the design.
		{"agent-b", Weights{Read: 1, CacheWrite: 1.25, CacheRead: 0.25, Written: 4, Reasoning: 0}},
		// A source with no row uses the default row.
		{"agent-a", Weights{Read: 1, CacheWrite: 1.25, CacheRead: 0.2, Written: 4, Reasoning: 5}},
		{"", Weights{Read: 1, CacheWrite: 1.25, CacheRead: 0.2, Written: 4, Reasoning: 5}},
		{"default", Weights{Read: 1, CacheWrite: 1.25, CacheRead: 0.2, Written: 4, Reasoning: 5}},
	}
	for _, tc := range cases {
		if got := WeightsFor(tc.source, cfg); got != tc.want {
			t.Errorf("%q: got %+v, want %+v", tc.source, got, tc.want)
		}
	}
	// A row without a default row falls back to the design for the rest.
	cfg.Usage.Weights = map[string]config.UsageWeights{"agent-b": {Reasoning: f(0)}}
	if got := WeightsFor("agent-b", cfg); got != (Weights{Read: 1, CacheWrite: 1.25, CacheRead: 0.1, Written: 5, Reasoning: 0}) {
		t.Errorf("no default row: %+v", got)
	}
}

func TestWeightsForUsesTheRowInUsage(t *testing.T) {
	cfg := config.Default()
	cfg.Usage.Weights = map[string]config.UsageWeights{"agent-b": {Reasoning: f(0)}}
	n := func(v int64) *int64 { return &v }
	r := Report{Source: "agent-b", Tokens: Tokens{Written: n(10), Reasoning: n(100)}}
	if got := Usage(r, WeightsFor(r.Source, cfg)); got != 50 {
		t.Errorf("usage %v, want 50 (reasoning counted inside written)", got)
	}
}

// The example file shows the design's defaults.
func TestExampleFileShowsTheDefaults(t *testing.T) {
	cfg, err := config.Load("../../.mergepace.example.yml")
	if err != nil {
		t.Fatal(err)
	}
	row := cfg.Usage.Weights[config.DefaultSource]
	if row.Read == nil || row.CacheWrite == nil || row.CacheRead == nil || row.Written == nil || row.Reasoning == nil {
		t.Fatalf("the example's default row leaves a weight out: %+v", row)
	}
	if got := WeightsFor("any", cfg); got != DefaultWeights() {
		t.Errorf("example weights %+v, want %+v", got, DefaultWeights())
	}
}
