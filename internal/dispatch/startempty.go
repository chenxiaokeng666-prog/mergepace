package dispatch

// Why a finished run is told not to take new work (start_info's
// take_new_work: false), #6453.
const (
	// NoNewWorkOpenLimit: the open pull request limit is reached, so a new
	// task's pull request would only wait.
	NoNewWorkOpenLimit = "open_limit"
	// NoNewWorkNoTask: no free task fits the run's tier, and main needs no
	// fix.
	NoNewWorkNoTask = "no_free_task"
)

// NewWorkFacts is what take-new-work is decided from, all saved or cached
// reads (no code host call).
type NewWorkFacts struct {
	// OpenLimitReached: the repository's open pull request limit is reached.
	OpenLimitReached bool
	// MainToFix: main is red and nobody holds the fix (next_task hands it
	// out first, whatever the tier or the limit).
	MainToFix bool
	// FreeReady is how many free tasks are ready; FreeTier the highest tier
	// among them ("" when not known); Max the run's highest tier.
	FreeReady int
	FreeTier  string
	Max       Tier
}

// TakeNewWork says whether a run that finished its job should call
// next_task for new work. When not, why is one of the NoNewWork codes. It
// fails open on what it can't tell (an unknown free tier counts as
// fitting): one call costs far less than a task left undone. The fix for
// main always counts.
func TakeNewWork(f NewWorkFacts) (take bool, why string) {
	if f.MainToFix {
		return true, ""
	}
	if f.OpenLimitReached {
		return false, NoNewWorkOpenLimit
	}
	if f.FreeReady <= 0 || (f.FreeTier != "" && !TierAtMost(ParseTier(f.FreeTier), f.Max)) {
		return false, NoNewWorkNoTask
	}
	return true, ""
}
