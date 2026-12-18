package launcher

import (
	"hash/fnv"
	"time"
)

// Trials: a launcher marked broken is tried again on its own (#2448), so a
// cause that went away (a fixed Mergepace bug, an outage that ended, a
// token someone renewed) doesn't need a person to press Test.

const (
	// TrialFirst is how long after a broken launcher's newest start its
	// first trial comes; each trial in the last day doubles the wait.
	TrialFirst = 30 * time.Minute
	// TrialMaxWait caps the wait between trials.
	TrialMaxWait = 6 * time.Hour
	// TrialsPerDay caps the Test starts (by a person or a trial) after
	// which no trial is made in a day.
	TrialsPerDay = 4
	// trialDay is the window TrialsPerDay counts in.
	trialDay = 24 * time.Hour
	// trialSpread spreads each launcher's trials over this much, by its
	// ID, so launchers marked broken at once aren't all tried at once.
	trialSpread = 5 * time.Minute
)

// TrialDue says whether a broken launcher (id) may get a trial start at
// now. starts are that launcher's starts in the last day or more, in any
// order; isTest tells which are Test starts (by a person or an earlier
// trial). The wait from the newest start is TrialFirst, doubled for each
// Test start in the last day, up to TrialMaxWait, plus the launcher's own
// spread; after TrialsPerDay Test starts in the last day there is none.
func TrialDue(id string, starts []Start, isTest func(Start) bool, now time.Time) bool {
	var newest time.Time
	tests := 0
	for _, s := range starts {
		if s.At.After(newest) {
			newest = s.At
		}
		if isTest(s) && now.Sub(s.At) < trialDay {
			tests++
		}
	}
	if tests >= TrialsPerDay {
		return false
	}
	wait := TrialFirst
	for i := 0; i < tests && wait < TrialMaxWait; i++ {
		wait *= 2
	}
	wait = min(wait, TrialMaxWait) + trialOffset(id)
	return newest.IsZero() || !now.Before(newest.Add(wait))
}

// trialOffset is id's place in trialSpread.
func trialOffset(id string) time.Duration {
	h := fnv.New32a()
	h.Write([]byte(id))
	return time.Duration(h.Sum32()%uint32(trialSpread/time.Second)) * time.Second
}
