package usage

import (
	"strconv"
	"time"
)

// Coverage is how many of a repository's runs reported their usage: the one
// count behind "from 52 of 60 runs" on Setup, All repositories, the Report
// and Agents (usage design, "from N of M runs", over the last
// CoverageDays). Every screen builds it here, so they show the same numbers.
type Coverage struct {
	Ran     int // runs that reported usage
	Unknown int // runs that didn't
}

const (
	// CoverageDays is how many days coverage reads, today included: "last
	// 7 days" everywhere.
	CoverageDays = 7
	// CoverageEnough is the share of runs that must report usage for a
	// usage number to show; under it the number is "not known".
	CoverageEnough = 0.7
)

// CoverageRange is the first and last UTC date coverage reads at now.
func CoverageRange(now time.Time) (from, to time.Time) {
	to = now.UTC()
	return to.AddDate(0, 0, -(CoverageDays - 1)), to
}

// Add counts a day's runs that reported and that didn't.
func (c *Coverage) Add(ran, unknown int) {
	c.Ran += ran
	c.Unknown += unknown
}

// Runs is all the runs counted.
func (c Coverage) Runs() int { return c.Ran + c.Unknown }

// Enough reports whether at least CoverageEnough of the runs reported.
func (c Coverage) Enough() bool {
	return float64(c.Ran) >= CoverageEnough*float64(c.Runs())
}

// Text is "52 of 60 runs" ("1 of 1 run").
func (c Coverage) Text() string {
	n := strconv.Itoa(c.Runs()) + " runs"
	if c.Runs() == 1 {
		n = "1 run"
	}
	return strconv.Itoa(c.Ran) + " of " + n
}

// From is "from 52 of 60 runs".
func (c Coverage) From() string { return "from " + c.Text() }
