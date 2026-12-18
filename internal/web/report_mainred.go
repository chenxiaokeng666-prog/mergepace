package web

import (
	"html/template"
	"slices"
	"strconv"
	"time"

	"github.com/mergepace/mergepace/internal/stats"
)

// reportRedRows is the most episodes the Report lists (the newest).
const reportRedRows = 10

// reportMainRed is the Report's "Main red time" section: when main's tests
// failed, how often, how many passed on a re-run and how long it took to be
// green again, each episode with its cause. It is built from saved events
// only (stats.MainRedEpisodes), never a git-host read.
type reportMainRed struct {
	// Count is the fold's summary ("2 times"), Summary the sentence under it.
	Count   string
	Summary string
	Days    []reportRedDay
	Rows    []reportRedRow
	More    string // "Showing the newest 10 of 14.", "" when all are shown
}

// reportRedDay is one day with some red time.
type reportRedDay struct {
	Day  time.Time
	Time time.Duration
}

// reportRedRow is one episode, in plain words.
type reportRedRow struct {
	Started, Lasted, Cause, Commit, Held string
}

// redCauseWords says why main went green again, in plain words.
func redCauseWords(e stats.RedEpisode) string {
	switch e.Cause {
	case stats.CauseFixed:
		return "Fixed by a pull request"
	case stats.CauseFlaky:
		return "Passed on a re-run"
	case stats.CauseReverted:
		return "Mergepace reverted the merge"
	}
	if e.Open {
		return "Still failing"
	}
	return "Not known"
}

// reportMainRedFor builds the section for the period from..to (to is the
// start of the last day) from the episodes, or nil when main was never red
// in it.
func reportMainRedFor(eps []stats.RedEpisode, from, to, now time.Time) *reportMainRed {
	end := to.AddDate(0, 0, 1)
	sum := stats.SummarizeRed(eps, from, end, now)
	var inPeriod []stats.RedEpisode
	for _, e := range eps {
		last := e.End
		if e.Open || last.IsZero() {
			last = now
		}
		if e.Start.Before(end) && last.After(from) {
			inPeriod = append(inPeriod, e)
		}
	}
	if len(inPeriod) == 0 {
		return nil
	}
	v := &reportMainRed{Count: plural2(sum.Episodes, "time", "times")}
	v.Summary = "Main's tests failed " + plural2(sum.Episodes, "time", "times") + " in this period."
	if sum.Episodes > 0 {
		v.Summary += " " + strconv.Itoa(int(sum.FlakyShare*100+0.5)) + "% passed on a re-run (flaky)."
	}
	if sum.MedianToGreen > 0 {
		v.Summary += " The usual time until the tests passed again was " + stats.Duration(sum.MedianToGreen) + "."
	}
	for day, d := range sum.RedPerDay {
		v.Days = append(v.Days, reportRedDay{Day: day, Time: d})
	}
	slices.SortFunc(v.Days, func(a, b reportRedDay) int { return a.Day.Compare(b.Day) })
	slices.Reverse(inPeriod) // newest first
	if len(inPeriod) > reportRedRows {
		v.More = "Showing the newest " + strconv.Itoa(reportRedRows) + " of " + strconv.Itoa(len(inPeriod)) + "."
		inPeriod = inPeriod[:reportRedRows]
	}
	for _, e := range inPeriod {
		row := reportRedRow{Started: e.Start.UTC().Format("2 Jan 15:04") + " UTC", Cause: redCauseWords(e), Commit: e.Commit, Held: "–"}
		if e.Open {
			row.Lasted = stats.Duration(now.Sub(e.Start)) + " so far"
		} else {
			row.Lasted = stats.Duration(e.End.Sub(e.Start))
		}
		if e.BrokenBy > 0 {
			row.Commit = "#" + strconv.Itoa(e.BrokenBy)
		}
		if row.Commit == "" {
			row.Commit = "–"
		}
		if n := len(e.Held); n > 0 {
			row.Held = strconv.Itoa(n)
		}
		v.Rows = append(v.Rows, row)
	}
	return v
}

// plural2 is "1 time", "2 times".
func plural2(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// DaysTable is the red time of each day that had some.
func (v *reportMainRed) DaysTable() *uiTable {
	t := &uiTable{Label: "Main red time per day", RowHead: true, Head: []string{"Day", "Tests failing"}}
	for _, d := range v.Days {
		t.Rows = append(t.Rows, []template.HTML{cellText(d.Day.Format("Mon 2 Jan")), cellText(stats.Duration(d.Time))})
	}
	return t
}

// Table is the episodes with their causes.
func (v *reportMainRed) Table() *uiTable {
	t := &uiTable{Label: "Times main went red", RowHead: true, Head: []string{"Started", "Lasted", "Why it passed again", "Broken by", "Pull requests held"}}
	for _, r := range v.Rows {
		t.Rows = append(t.Rows, []template.HTML{cellText(r.Started), cellText(r.Lasted), cellText(r.Cause), cellText(r.Commit), cellText(r.Held)})
	}
	return t
}

// fillRed sets the red-episode numbers of one week from the episodes
// (saved events): how many started, the flaky share and the median time to
// green. to is the week's last day, as statsPeriod gives it.
func fillRed(w *stats.Week, eps []stats.RedEpisode, from, to, now time.Time) {
	sum := stats.SummarizeRed(eps, from, to.AddDate(0, 0, 1), now)
	w.RedEpisodes, w.RedFlakyShare, w.RedToGreen = sum.Episodes, sum.FlakyShare, sum.MedianToGreen
}
