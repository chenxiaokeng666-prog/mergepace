package dispatch

import "testing"

func TestTakeNewWork(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		f    NewWorkFacts
		take bool
		why  string
	}{
		"free task":     {NewWorkFacts{FreeReady: 2, FreeTier: "standard", Max: TierStrong}, true, ""},
		"unknown tier":  {NewWorkFacts{FreeReady: 1, Max: TierLight}, true, ""},
		"none ready":    {NewWorkFacts{Max: TierStrong}, false, NoNewWorkNoTask},
		"tier too high": {NewWorkFacts{FreeReady: 1, FreeTier: "strong", Max: TierStandard}, false, NoNewWorkNoTask},
		"open limit":    {NewWorkFacts{OpenLimitReached: true, FreeReady: 3, FreeTier: "light", Max: TierStrong}, false, NoNewWorkOpenLimit},
		"main to fix":   {NewWorkFacts{MainToFix: true, OpenLimitReached: true, Max: TierLight}, true, ""},
	} {
		take, why := TakeNewWork(c.f)
		if take != c.take || why != c.why {
			t.Errorf("%s: got %v %q, want %v %q", name, take, why, c.take, c.why)
		}
	}
}
