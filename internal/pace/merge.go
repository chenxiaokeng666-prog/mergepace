package pace

import (
	"fmt"
	"math"
	"time"
)

// The merge ceiling (launch design, "From 1 agent to 1,000 or more", part
// 1): with "branches must be up to date" on the code host, every merge
// makes the other open pull requests run their CI again, so a repository
// merges about 60 ÷ (median PR CI minutes) pull requests an hour. More
// builders than that only make stale pull requests, so the pace target is
// at most the ceiling times the median hours a pull request takes from
// claim to ready.
const (
	// MergeWindow is how far back merges are measured.
	MergeWindow = 7 * 24 * time.Hour
	// MinMerges is how many merges in MergeWindow the measures need: with
	// fewer they are unknown and today's pace applies.
	MinMerges = 20
)

// MergeFlow is what was measured over MergeWindow for one repository.
type MergeFlow struct {
	// Merges is how many agent pull requests merged.
	Merges int
	// CIMinutes is the median minutes a merged pull request's tests took
	// (0 when unknown).
	CIMinutes float64
	// ReadyHours is the median hours from the claim to the pull request
	// being ready: tests passed and approved (0 when unknown).
	ReadyHours float64
}

// MergeCeiling is the most merges an hour that are possible, and the
// median hours to ready it is multiplied by.
type MergeCeiling struct {
	PerHour    float64
	ReadyHours float64
}

// Ceiling works out the merge ceiling from f. ok is false (no ceiling,
// today's pace) when the code host doesn't require branches to be up to
// date or it isn't known, fewer than MinMerges merges were measured, or
// either median is unknown.
func Ceiling(f MergeFlow, upToDate bool) (c MergeCeiling, ok bool) {
	if !upToDate || f.Merges < MinMerges || f.CIMinutes <= 0 || f.ReadyHours <= 0 {
		return MergeCeiling{}, false
	}
	return MergeCeiling{PerHour: 60 / f.CIMinutes, ReadyHours: f.ReadyHours}, true
}

// Agents is the most agents the ceiling lets work at once: the ceiling
// times the median hours to ready, rounded down, at least 1.
func (c MergeCeiling) Agents() int {
	return max(1, int(math.Floor(c.PerHour*c.ReadyHours)))
}

// Hourly is PerHour as a whole number for a sentence, at least 1.
func (c MergeCeiling) Hourly() int {
	return max(1, int(math.Round(c.PerHour)))
}

// capped limits d to the ceiling c (never below l.Min): the new decision,
// and whether the ceiling lowered it.
func capped(d Decision, c MergeCeiling, l Limits) (Decision, bool) {
	most := c.Agents()
	if l.Min > most {
		most = l.Min
	}
	if d.Agents <= most {
		return d, false
	}
	return Decision{
		Agents:        most,
		Reason:        fmt.Sprintf("merging is the limit: about %d an hour, so no more than %d agents can work", c.Hourly(), most),
		MergesPerHour: c.Hourly(),
	}, true
}

// TrainCeiling is the merge ceiling while Mergepace's own merge train runs
// for the repository (launch design, "Merge train when the code host has
// no queue", "Pace"): train size × 60 ÷ the median minutes a train's CI
// takes, since a train merges up to size pull requests on one run. It has
// no up-to-date rule to wait for. ok is false (the Ceiling rules apply)
// when the size is below 2, the train's median is unknown, or fewer than
// MinMerges merges or the median hours to ready are unknown.
func TrainCeiling(f MergeFlow, size int, trainMinutes float64) (c MergeCeiling, ok bool) {
	if size < 2 || trainMinutes <= 0 || f.Merges < MinMerges || f.ReadyHours <= 0 {
		return MergeCeiling{}, false
	}
	return MergeCeiling{PerHour: float64(size) * 60 / trainMinutes, ReadyHours: f.ReadyHours}, true
}
