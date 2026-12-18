package setupcheck

import (
	"strconv"
	"time"

	"github.com/mergepace/mergepace/internal/usage"
)

// UsageShare (in percent) is how many of the runs of the last 7 days must
// have reported for the usage row to be done.
const UsageShare = 90

// LastRun is the newest run Mergepace started that called in.
type LastRun struct {
	// Reported: a report with the run's start ID came.
	Reported bool
	// Ago is how long ago the run was started.
	Ago time.Duration
}

// UsageFacts are what the stored usage reports say about a repository.
type UsageFacts struct {
	// Read is false when the reports couldn't be read: the row is unknown.
	Read bool
	// Cover is the usage coverage of the last 7 days (usage.Coverage), the
	// count every screen shows.
	Cover usage.Coverage
	// Snapped is how many of the runs that reported sent a snapshot (totals
	// so far) while they ran, so Mergepace could see their usage early.
	Snapped int
	// Hook: the usage hook is already on the default branch and wired into
	// its settings. Add it is not offered then, and the runs from before
	// the first report are not counted (they couldn't report).
	Hook bool
	// Since is when the counted runs begin, when Cover and Snapped count
	// only the runs since the first report (the usage hook was installed
	// part-way through the 7 days); zero when they cover all 7 days.
	Since time.Time
	// Last is the newest run that called in; nil when there is none.
	Last *LastRun
	// Budget: a usage budget is set at this repository or above it.
	Budget bool
}

// UsageRow is the row "Agents report their usage" (usage design, "Boards
// still to draw"): done when 90% of the runs of the last 7 days reported and, once a
// usage budget is set, sent a snapshot before each Mergepace call;
// otherwise a problem that says how many runs aren't known. Without a
// reading it is unknown, never done.
func UsageRow(u UsageFacts) Row {
	v := []string{}
	if !u.Read {
		return unknown(KeyUsageReport, v)
	}
	n, reported, snapped := u.Cover.Runs(), u.Cover.Ran, min(u.Snapped, u.Cover.Ran)
	last := "none yet"
	if u.Last != nil {
		last = "no"
		if u.Last.Reported {
			last = "yes"
		}
		last += " (" + Ago(u.Last.Ago) + ")"
	}
	nv := func(k int) []string {
		return []string{"{n}", strconv.Itoa(n), "{k}", strconv.Itoa(k), "{missing}", strconv.Itoa(n - k), "{last}", last,
			"{since}", u.Since.UTC().Format("2 Jan")}
	}
	// Counted from the first report: the text says "since 20 Nov", not
	// "in the last 7 days".
	d := func(key string) string {
		if u.Since.IsZero() {
			return key
		}
		return key + ".since"
	}
	switch {
	case n == 0:
		return problem(KeyUsageReport, "usage_none", v, "usage_none.detail")
	case reported*100 < n*UsageShare:
		return problem(KeyUsageReport, "usage_missing", nv(reported), d("usage_missing.detail"))
	case u.Budget && snapped*100 < n*UsageShare:
		return problem(KeyUsageReport, "usage_no_snapshots", nv(snapped), d("usage_no_snapshots.detail"))
	case u.Budget:
		return done(KeyUsageReport, v, say(d("usage_report.detail.limit"), nv(snapped)...))
	}
	return done(KeyUsageReport, v, say(d("usage_report.detail"), nv(reported)...))
}
