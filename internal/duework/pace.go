package duework

import "time"

// Pace is how often a job reads another service for one repository
// (AGENTS.md, "Events first, not timers"): every Busy while the repository
// is busy, slower as it goes quiet (a quarter of the time it has been
// quiet), at most every Quiet, and not at all once it has been quiet for
// Stop: then the next event wakes it (Scheduler.Wake). The zero Pace uses
// the defaults below.
type Pace struct {
	Busy  time.Duration // the fastest pace; default DefaultBusy
	Quiet time.Duration // the slowest pace; default DefaultQuiet
	Stop  time.Duration // quiet this long, it stops; default DefaultStop
}

const (
	// DefaultBusy is a busy repository's pace: a timer that reads another
	// service runs every 10 minutes or more.
	DefaultBusy = 10 * time.Minute
	// DefaultQuiet is a quiet repository's pace: at most every few hours.
	DefaultQuiet = 3 * time.Hour
	// DefaultStop is how long a repository stays quiet before its job
	// stops until the next event.
	DefaultStop = 3 * 24 * time.Hour
)

// Next is when the job is next due for a repository whose last activity
// (an event, an agent at work, a pull request open, a visit: whatever the
// job counts; now while it is busy) was at last, after a run at now. It is
// zero, not due until woken, when the repository has been quiet for Stop
// or has no activity known.
func (p Pace) Next(now, last time.Time) time.Time {
	busy, quiet, stop := p.Busy, p.Quiet, p.Stop
	if busy <= 0 {
		busy = DefaultBusy
	}
	if quiet <= 0 {
		quiet = DefaultQuiet
	}
	quiet = max(quiet, busy)
	if stop <= 0 {
		stop = DefaultStop
	}
	if last.IsZero() {
		return time.Time{}
	}
	since := max(now.Sub(last), 0)
	if since >= stop {
		return time.Time{}
	}
	return now.Add(min(max(since/4, busy), quiet))
}
