package stats

import (
	"sort"
	"time"

	"github.com/mergepace/mergepace/internal/pace"
)

// readyParts are the parts a pull request spends between its claim and
// being ready (tests passed and approved): everything except waiting for
// an agent or a free task before the claim, waiting to be merged after it
// is ready, and being held by the rules.
var readyParts = []string{PartWorking, PartTests, PartFixTests, PartFixReview, PartReviewAgent, PartReviewPeople}

// MergeFlow measures the pull requests that merged in the last
// pace.MergeWindow before now, for the merge ceiling of the pace (launch
// design, "From 1 agent to 1,000 or more", part 1): how many merged, the
// median minutes a merged pull request's tests took per run, and the median
// hours from its claim to ready. A median of nothing is 0 (unknown).
func MergeFlow(rows []Pull, now time.Time) pace.MergeFlow {
	var f pace.MergeFlow
	var ci, ready []float64
	for _, p := range rows {
		if p.Outcome != OutcomeMerged || p.Ended.IsZero() || p.Ended.After(now) || now.Sub(p.Ended) > pace.MergeWindow {
			continue
		}
		f.Merges++
		if n := p.Started[PartTests]; n > 0 && p.Seconds[PartTests] > 0 {
			ci = append(ci, p.Seconds[PartTests]/float64(n)/60)
		}
		var sec float64
		for _, part := range readyParts {
			sec += p.Seconds[part]
		}
		if sec > 0 {
			ready = append(ready, sec/3600)
		}
	}
	f.CIMinutes, f.ReadyHours = medianOf(ci), medianOf(ready)
	return f
}

func medianOf(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	sort.Float64s(v)
	if n := len(v); n%2 == 0 {
		return (v[n/2-1] + v[n/2]) / 2
	}
	return v[len(v)/2]
}
