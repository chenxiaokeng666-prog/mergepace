package sim

import (
	"context"
	"fmt"
	"strings"
)

// Noisy is the load test for limits per organization (launch design,
// "Limits per organization on a shared server"): one organization at its
// calls cap and its waiting worker slots cap with many agents, next to a small one. It runs the small
// organization alone, then next to the large one, and checks that the
// small one's next_task and can_merge answer times (95th percentile) stay
// within 20% and that none of its calls is refused.
type Noisy struct {
	// Large and Small are the agents of each organization (1,000 and 5 in
	// the nightly run).
	Large, Small int
	// CallsPerMinute is the large organization's calls cap, low enough
	// that it reaches it; the small one keeps the server's default.
	CallsPerMinute int
	// WaitSlots is the large organization's waiting worker slots cap, and
	// Waiters how many waiting workers each organization opens a wait for
	// every round (the large one opens twice as many as its cap, so it
	// reaches it; the small one far fewer than the server's default cap).
	// Waiters 0 leaves waits out.
	WaitSlots, Waiters int
	// Base is the rest of the settings (hours, task time, seed …); its
	// agents, repositories and organizations are replaced.
	Base Config
	// SkipTimes leaves out the answer-time comparison, for runs too short
	// or too busy for wall-clock times to mean anything (the unit test
	// next to other packages' tests); refusals are still checked.
	SkipTimes bool
}

// NoisyDefaults is the nightly scenario: 1,000 agents next to 5, 4 hours.
func NoisyDefaults() Noisy {
	base := Defaults()
	base.Hours = 4
	return Noisy{Large: 1000, Small: 5, CallsPerMinute: 10, WaitSlots: 20, Waiters: 3, Base: base}
}

// NoisyResult is both runs and the verdict.
type NoisyResult struct {
	Alone, Shared *Report
	// Small is the small organization (org2 when shared, org1 alone).
	AloneSmall, SharedSmall OrgReport
	// Problems is what failed, in words; empty means the scenario passed.
	Problems []string
}

// answerSlackMs is added to the 20% allowed: wall-clock answers of a few
// milliseconds vary by more than 20% from run to run on any machine.
const answerSlackMs = 10

// Run runs the scenario.
func (n Noisy) Run(ctx context.Context) (*NoisyResult, error) {
	alone, shared := n.Base, n.Base
	alone.OrgAgents, alone.OrgCalls = []int{n.Small}, 0
	shared.OrgAgents, shared.OrgCalls = []int{n.Large, n.Small}, n.CallsPerMinute
	if n.Waiters > 0 {
		alone.OrgWaits = []int{n.Waiters}
		shared.OrgWaits, shared.OrgWaitSlots = []int{2 * n.WaitSlots, n.Waiters}, n.WaitSlots
	}
	a, err := Run(ctx, alone)
	if err != nil {
		return nil, err
	}
	b, err := Run(ctx, shared)
	if err != nil {
		return nil, err
	}
	r := &NoisyResult{Alone: a, Shared: b, AloneSmall: a.Orgs[0], SharedSmall: b.Orgs[1]}
	n.judge(r)
	return r, nil
}

// judge fills r.Problems from both runs.
func (n Noisy) judge(r *NoisyResult) {
	large := r.Shared.Orgs[0]
	if large.Refused == 0 {
		r.Problems = append(r.Problems, fmt.Sprintf("the large organization never reached its cap of %d calls a minute, so the test shows nothing: raise its agents or lower the cap.", n.CallsPerMinute))
	}
	if n.Waiters > 0 {
		if large.WaitsRefused == 0 {
			r.Problems = append(r.Problems, fmt.Sprintf("the large organization never reached its cap of %d waiting worker slots, so the test shows nothing: raise its waiters or lower the cap.", n.WaitSlots))
		}
		if s := r.SharedSmall; s.Waits == 0 {
			r.Problems = append(r.Problems, "the small organization's waiting workers made no waits, so its waits can't be checked.")
		} else if s.WaitsRefused > 0 {
			r.Problems = append(r.Problems, fmt.Sprintf("%d of the small organization's %d waits were refused for waiting slots.", s.WaitsRefused, s.Waits))
		}
	}
	if s := r.SharedSmall; s.Refused > 0 {
		r.Problems = append(r.Problems, fmt.Sprintf("%d of the small organization's %d calls were refused.", s.Refused, s.Calls))
	}
	for _, c := range []struct {
		what                    string
		alone, shared           float64
		aloneCalls, sharedCalls int
	}{
		{"next_task", r.AloneSmall.NextP95, r.SharedSmall.NextP95, r.AloneSmall.NextCalls, r.SharedSmall.NextCalls},
		{"can_merge", r.AloneSmall.CanMergeP95, r.SharedSmall.CanMergeP95, r.AloneSmall.MergeCalls, r.SharedSmall.MergeCalls},
	} {
		if n.SkipTimes {
			continue
		}
		if c.aloneCalls == 0 || c.sharedCalls == 0 {
			r.Problems = append(r.Problems, fmt.Sprintf("the small organization made no %s calls in one of the runs, so its answer times can't be compared.", c.what))
			continue
		}
		if c.shared > 1.2*c.alone+answerSlackMs {
			r.Problems = append(r.Problems, fmt.Sprintf("the small organization's %s answers took %.1f ms (95th percentile) next to the large one, against %.1f ms alone: more than 20%% slower.", c.what, c.shared, c.alone))
		}
	}
}

// Text is the result for people.
func (r *NoisyResult) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Small organization alone: next_task %.1f ms, can_merge %.1f ms (95th percentile).\n", r.AloneSmall.NextP95, r.AloneSmall.CanMergeP95)
	fmt.Fprintf(&b, "Small organization next to the large one: next_task %.1f ms, can_merge %.1f ms; %d of its %d calls refused.\n",
		r.SharedSmall.NextP95, r.SharedSmall.CanMergeP95, r.SharedSmall.Refused, r.SharedSmall.Calls)
	fmt.Fprintf(&b, "Large organization (%d agents): %d of %d calls refused for its calls a minute.\n",
		r.Shared.Orgs[0].Agents, r.Shared.Orgs[0].Refused, r.Shared.Orgs[0].Calls)
	if r.SharedSmall.Waits > 0 {
		fmt.Fprintf(&b, "Waiting workers: the small organization's %d of %d waits refused; the large one's %d of %d.\n",
			r.SharedSmall.WaitsRefused, r.SharedSmall.Waits, r.Shared.Orgs[0].WaitsRefused, r.Shared.Orgs[0].Waits)
	}
	if len(r.Problems) == 0 {
		b.WriteString("Passed.\n")
	}
	for _, p := range r.Problems {
		b.WriteString("Failed: " + p + "\n")
	}
	return b.String()
}
