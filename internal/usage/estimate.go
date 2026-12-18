package usage

import (
	"fmt"
	"math"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Kinds of unit an estimate is made for, besides RoleBuilder (a whole task)
// and RoleMerger.
const (
	RoleFix    = "fix"    // a fix round after changes were asked
	RoleReview = "review" // one review of one pull request at one head
	RoleSetup  = "setup"  // a run's start up to its first claim or review
)

// How sure an estimate is.
const (
	ConfidenceGood  = "good"
	ConfidenceFair  = "fair"
	ConfidenceGuess = "a guess"
)

const (
	// estimateWindow is how far back samples count.
	estimateWindow = 90 * 24 * time.Hour
	// estimateCap is how many of the newest samples of a group the
	// percentiles are taken over, so the work stays bounded.
	estimateCap = 500
	// estimateMin is how many samples a group needs to be used.
	estimateMin = 5
	// goodMin is how many samples "good" needs.
	goodMin = 20
	// goodSpread is the widest range (high end over low end) "good" allows.
	goodSpread = 3
)

// Features describe a finished (or upcoming) unit of work. Project and
// Organization may be empty: the groups that need them are then skipped.
type Features struct {
	Repo         string
	Project      string
	Organization string
	Role         string // RoleBuilder, RoleFix, RoleReview, RoleMerger, RoleSetup
	Tier         string // "light", "standard", "strong"
	Area         string // see Area
	Size         string // see TaskSize and LinesSize
}

// Sample is one finished unit with its usage in tokens. Known is false when
// any of the unit's runs didn't report: such a sample is left out.
type Sample struct {
	Features
	Tokens float64
	At     time.Time
	Known  bool
}

// Estimate is what a unit is expected to use.
type Estimate struct {
	Median     int64 // shown as "about"
	Low        int64 // 20th percentile
	High       int64 // 80th percentile: what reservations use
	Samples    int   // how many samples it comes from (0 for the default)
	Group      int   // 1 (most similar) to 6 (the fixed default)
	Confidence string
}

// Area is the first path segment shared by all of a task's paths, or
// "several". A path with no directory ("README.md") has the segment "".
func Area(paths []string) string {
	area := ""
	for i, p := range paths {
		p = strings.TrimPrefix(path.Clean(strings.TrimSpace(p)), "/")
		seg, _, nested := strings.Cut(p, "/")
		if !nested {
			seg = ""
		}
		if i == 0 {
			area = seg
		} else if seg != area {
			return "several"
		}
	}
	if len(paths) == 0 {
		return "several"
	}
	return area
}

// TaskSize buckets a task by its number of Paths entries: "1", "2-3", "4+".
func TaskSize(paths int) string {
	switch {
	case paths <= 1:
		return "1"
	case paths <= 3:
		return "2-3"
	}
	return "4+"
}

// LinesSize buckets a pull request by changed lines, for reviews and fixes:
// "50", "300", "1000", "more".
func LinesSize(lines int) string {
	switch {
	case lines <= 50:
		return "50"
	case lines <= 300:
		return "300"
	case lines <= 1000:
		return "1000"
	}
	return "more"
}

// defaultTokens is the fixed estimate when there is no history. An unknown
// builder tier counts as the strongest (fail closed).
func defaultTokens(role, tier string) int64 {
	switch role {
	case RoleBuilder:
		switch tier {
		case "light":
			return 60_000
		case "standard":
			return 200_000
		}
		return 500_000
	case RoleFix, RoleReview:
		return 80_000
	}
	// merger, setup, and anything not known: the smallest default.
	return 20_000
}

// EstimateFor walks the ladder: the first group with 5 or more samples from
// the last 90 days (only units whose runs all reported) gives the estimate;
// without one, the fixed default.
func EstimateFor(f Features, samples []Sample, now time.Time) Estimate {
	cutoff := now.Add(-estimateWindow)
	var recent []Sample
	for _, s := range samples {
		if s.Known && s.Role == f.Role && s.Tier == f.Tier && s.At.After(cutoff) && !s.At.After(now) && s.Tokens >= 0 {
			recent = append(recent, s)
		}
	}
	same := func(a, b string) bool { return a != "" && a == b }
	groups := []func(s Sample) bool{
		func(s Sample) bool {
			return same(s.Repo, f.Repo) && s.Area == f.Area && s.Size == f.Size
		},
		func(s Sample) bool { return same(s.Repo, f.Repo) && s.Area == f.Area },
		func(s Sample) bool { return same(s.Repo, f.Repo) },
		func(s Sample) bool { return same(s.Project, f.Project) },
		func(s Sample) bool { return same(s.Organization, f.Organization) },
	}
	for i, match := range groups {
		var in []Sample
		for _, s := range recent {
			if match(s) {
				in = append(in, s)
			}
		}
		if len(in) < estimateMin {
			continue
		}
		slices.SortStableFunc(in, func(a, b Sample) int { return b.At.Compare(a.At) })
		if len(in) > estimateCap {
			in = in[:estimateCap]
		}
		v := make([]float64, len(in))
		for j, s := range in {
			v[j] = s.Tokens
		}
		slices.Sort(v)
		e := Estimate{
			Median:  int64(math.Round(quantile(v, 0.5))),
			Low:     int64(math.Round(quantile(v, 0.2))),
			High:    int64(math.Round(quantile(v, 0.8))),
			Samples: len(v),
			Group:   i + 1,
		}
		e.Confidence = ConfidenceFair
		if i < 2 && len(v) >= goodMin && float64(e.High) <= goodSpread*float64(e.Low) {
			e.Confidence = ConfidenceGood
		}
		return e
	}
	d := defaultTokens(f.Role, f.Tier)
	return Estimate{Median: d, Low: d, High: 2 * d, Group: len(groups) + 1, Confidence: ConfidenceGuess}
}

// quantile is the exact value at fraction q of sorted v, interpolating
// between neighbours.
func quantile(v []float64, q float64) float64 {
	pos := q * float64(len(v)-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	return v[lo] + (v[hi]-v[lo])*(pos-float64(lo))
}

// Short writes a token count as people read it: under 1,000 as is, then
// "12k", "1.2M".
func Short(n int64) string {
	switch {
	case n < 1000:
		return strconv.FormatInt(n, 10)
	case n < 999_500:
		return strconv.FormatInt((n+500)/1000, 10) + "k"
	}
	m := strconv.FormatFloat(math.Round(float64(n)/100_000)/10, 'f', 1, 64)
	return strings.TrimSuffix(m, ".0") + "M"
}

// Sentence is the line shown on a task, review and so on. noun is the plural
// of what the samples are: "tasks", "reviews", "fix rounds".
func (e Estimate) Sentence(noun string) string {
	if e.Confidence == ConfidenceGuess {
		return fmt.Sprintf("about %s tokens (a guess: no history yet)", Short(e.Median))
	}
	return fmt.Sprintf("about %s tokens (usually %s to %s, from %d similar %s)",
		Short(e.Median), Short(e.Low), Short(e.High), e.Samples, noun)
}
