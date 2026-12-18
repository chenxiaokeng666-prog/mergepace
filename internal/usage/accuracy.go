package usage

import (
	"fmt"
	"sort"
	"strconv"
)

// Outcome is one finished task with the estimate that was shown when it was
// handed out (kept on its claim_granted) and what it really used.
type Outcome struct {
	Tier   string
	Median int64 // the shown "about"
	Low    int64 // the shown range
	High   int64
	Actual int64 // real usage in tokens
}

// TierAccuracy is how good the estimates were for one tier.
type TierAccuracy struct {
	Tier    string
	Tasks   int     // tasks counted
	InRange int     // tasks whose actual usage was within their shown range
	Ratio   float64 // actual ÷ estimate, on average (0 when no task had a usable estimate)
}

// Accuracy groups outcomes by tier, in tier order (light, standard,
// strong, then any other name). A task with a negative actual is left out;
// one whose estimate median is not above zero counts for the range but not
// for the ratio.
func Accuracy(outcomes []Outcome) []TierAccuracy {
	type acc struct {
		a      TierAccuracy
		sum    float64
		ratioN int
	}
	by := map[string]*acc{}
	for _, o := range outcomes {
		if o.Actual < 0 {
			continue
		}
		x := by[o.Tier]
		if x == nil {
			x = &acc{a: TierAccuracy{Tier: o.Tier}}
			by[o.Tier] = x
		}
		x.a.Tasks++
		if o.Actual >= o.Low && o.Actual <= o.High {
			x.a.InRange++
		}
		if o.Median > 0 {
			x.sum += float64(o.Actual) / float64(o.Median)
			x.ratioN++
		}
	}
	out := make([]TierAccuracy, 0, len(by))
	for _, x := range by {
		if x.ratioN > 0 {
			x.a.Ratio = x.sum / float64(x.ratioN)
		}
		out = append(out, x.a)
	}
	rank := func(t string) int {
		switch t {
		case "light":
			return 0
		case "standard":
			return 1
		case "strong":
			return 2
		}
		return 3
	}
	sort.Slice(out, func(i, j int) bool {
		if ri, rj := rank(out[i].Tier), rank(out[j].Tier); ri != rj {
			return ri < rj
		}
		return out[i].Tier < out[j].Tier
	})
	return out
}

// Sentence is the line the Report shows, or "" when there are no tasks yet.
func (a TierAccuracy) Sentence() string {
	if a.Tasks == 0 {
		return ""
	}
	s := fmt.Sprintf("Estimates were in range for %d of %d tasks", a.InRange, a.Tasks)
	if a.Ratio > 0 {
		s += "; actual usage was " + strconv.FormatFloat(a.Ratio, 'f', 1, 64) + " times the estimate on average"
	}
	return s
}
