package stats

import (
	"strconv"
	"time"

	"github.com/mergepace/mergepace/internal/usage"
)

// Week is one week's headline numbers of a repository (the weekly review,
// #2382): the last 7 days the Report's "This week vs last week" and the
// digest's "This week" both show. The web package fills it from the same
// stored rows the Report's other sections use, so every page and message
// shows the same numbers for the same 7 days.
type Week struct {
	// Ended is the agent pull requests that ended in the week: the
	// suggestions need MinEndedPulls of them.
	Ended  int
	Merged int
	// MergeMedian is the middle time to merge of the pull requests merged
	// in the week; 0 when none merged.
	MergeMedian time.Duration
	// Reviewed and ChangesAsked are the pull requests reviewed and those
	// that needed changes after a review.
	Reviewed, ChangesAsked int
	// MainRed is how long tests failed on main.
	MainRed time.Duration
	// RedEpisodes is how many times main went red in the week, RedFlakyShare
	// the part of those that passed on a re-run (0 to 1) and RedToGreen the
	// median time to green of the ended ones. The caller fills them from
	// RedSummary; zero means none.
	RedEpisodes   int
	RedFlakyShare float64
	RedToGreen    time.Duration
	// RunsIdle are the runs that did nothing; TasksDropped the tasks taken
	// and dropped without a pull request.
	RunsIdle, TasksDropped int
	// Partial is true when counting started after the week began: its
	// numbers are low, so WeekRows shows no number and no change for it.
	Partial bool
	// Usage is the week's agent usage; nil when it wasn't read or the
	// person may not see it: WeekRows then has no "Tokens per merged pull
	// request" row.
	Usage *WeekUsage
	// Lost is true when a day of the week lost events: its numbers may be
	// low, so WeekRows shows them with WeekMayBeLow after each.
	Lost bool
}

// WeekUsage is the usage the runs of a week reported, with how many runs
// did and didn't report.
type WeekUsage struct {
	Tokens  float64
	Ran     int // runs that reported usage
	Unknown int // runs that didn't
}

// WeekTokensLabel is the label of the row with the tokens per merged pull
// request, which the digest's usage line also reads.
const WeekTokensLabel = "Tokens per merged pull request"

// TokensPerMerged says the tokens per merged pull request of a week with
// merged pull requests merged: "about 210k (from 52 of 60 runs)", "not
// known" when no run reported, "not known (8 of 20 runs report)" when under
// 70% of the runs did, and "–" when nothing merged.
func TokensPerMerged(u *WeekUsage, merged int) string {
	c := usage.Coverage{Ran: u.Ran, Unknown: u.Unknown}
	switch {
	case merged <= 0:
		return weekDash
	case u.Ran <= 0:
		return "not known"
	case !c.Enough():
		return "not known (" + c.Text() + " report)"
	}
	return weekTokens(u.Tokens/float64(merged)) + " (" + c.From() + ")"
}

// weekTokens is a token count in a few words: "about 210k", "about 1.2M".
func weekTokens(n float64) string {
	switch {
	case n < 1000:
		return "about " + strconv.Itoa(int(n+0.5))
	case n < 1e6:
		return "about " + strconv.Itoa(int(n/1000+0.5)) + "k"
	}
	return "about " + strconv.FormatFloat(float64(int(n/1e5+0.5))/10, 'f', -1, 64) + "M"
}

// WeekRow is one line of "This week vs last week", in words: Last is "–"
// and Change is "" when last week has nothing to compare with.
type WeekRow struct {
	Label  string `json:"label"`
	This   string `json:"this_week"`
	Last   string `json:"last_week"`
	Change string `json:"change,omitempty"`
}

// WeekNotCounted is what a week that wasn't counted fully shows in place of
// its numbers.
const WeekNotCounted = "not counted fully"

// WeekMayBeLow follows a number of a week in which a day lost events.
const WeekMayBeLow = " (may be low)"

// weekDash is a number that isn't known (nothing merged, nothing reviewed).
const weekDash = "–"

// HasData reports whether the week has anything to show: a pull request
// ended, a run or a task was counted, or main broke.
func (w Week) HasData() bool {
	return w.Ended > 0 || w.Merged > 0 || w.Reviewed > 0 || w.MainRed > 0 || w.RedEpisodes > 0 || w.RunsIdle > 0 || w.TasksDropped > 0
}

// changedShare is the share of reviewed pull requests that needed changes,
// in whole percent; ok is false when none was reviewed.
func (w Week) changedShare() (pct int, ok bool) {
	if w.Reviewed <= 0 {
		return 0, false
	}
	return int((int64(w.ChangesAsked)*100 + int64(w.Reviewed)/2) / int64(w.Reviewed)), true
}

// WeekRows compares this week with last week, one row per number, in a
// fixed order: pull requests merged, time to merge, tokens per merged
// pull request (when usage is known), pull requests that
// needed changes, tests failing on main, times main went red, the flaky share of those,
// the median time to green, runs that did nothing and tasks
// dropped.
func WeekRows(this, last Week) []WeekRow {
	count := func(label string, a, b int) WeekRow {
		return WeekRow{Label: label, This: strconv.Itoa(a), Last: strconv.Itoa(b), Change: weekChange(int64(a)-int64(b), "")}
	}
	rows := []WeekRow{count("Pull requests merged", this.Merged, last.Merged)}

	ttm := WeekRow{Label: "Time to merge (usual)", This: weekDash, Last: weekDash}
	if this.Merged > 0 {
		ttm.This = Duration(this.MergeMedian)
	}
	if last.Merged > 0 {
		ttm.Last = Duration(last.MergeMedian)
	}
	if this.Merged > 0 && last.Merged > 0 {
		ttm.Change = weekChangeText(this.MergeMedian-last.MergeMedian, Duration)
	}
	rows = append(rows, ttm)

	if this.Usage != nil || last.Usage != nil {
		tok := WeekRow{Label: WeekTokensLabel, This: weekDash, Last: weekDash}
		if this.Usage != nil {
			tok.This = TokensPerMerged(this.Usage, this.Merged)
		}
		if last.Usage != nil {
			tok.Last = TokensPerMerged(last.Usage, last.Merged)
		}
		if this.Usage != nil && last.Usage != nil && this.Usage.known(this.Merged) && last.Usage.known(last.Merged) {
			tok.Change = weekChangeText(time.Duration(this.Usage.Tokens/float64(this.Merged)-last.Usage.Tokens/float64(last.Merged)), func(d time.Duration) string { return weekTokens(float64(d)) })
		}
		rows = append(rows, tok)
	}

	share := WeekRow{Label: "Pull requests that needed changes after review", This: weekDash, Last: weekDash}
	a, okA := this.changedShare()
	b, okB := last.changedShare()
	if okA {
		share.This = strconv.Itoa(a) + "%"
	}
	if okB {
		share.Last = strconv.Itoa(b) + "%"
	}
	if okA && okB {
		share.Change = weekChange(int64(a-b), " points")
	}
	rows = append(rows, share)

	red := WeekRow{Label: "Tests failing on main", This: Duration(this.MainRed), Last: Duration(last.MainRed)}
	red.Change = weekChangeText(this.MainRed-last.MainRed, Duration)
	rows = append(rows, red, count("Times main went red", this.RedEpisodes, last.RedEpisodes), this.redFlakyRow(last), this.redGreenRow(last))

	rows = append(rows, count("Runs that did nothing", this.RunsIdle, last.RunsIdle), count("Tasks dropped", this.TasksDropped, last.TasksDropped))
	for i := range rows {
		if this.Lost && !this.Partial && rows[i].This != weekDash {
			rows[i].This += WeekMayBeLow
		}
		if last.Lost && !last.Partial && rows[i].Last != weekDash {
			rows[i].Last += WeekMayBeLow
		}
	}
	if this.Partial || last.Partial {
		for i := range rows {
			if this.Partial {
				rows[i].This = WeekNotCounted
			}
			if last.Partial {
				rows[i].Last = WeekNotCounted
			}
			rows[i].Change = ""
		}
	}
	return rows
}

// redFlakyRow is the share of red episodes that passed on a re-run; a week
// with no episodes shows a dash.
func (w Week) redFlakyRow(last Week) WeekRow {
	row := WeekRow{Label: "Of those, passed on re-run (flaky)", This: weekDash, Last: weekDash}
	pct := func(x Week) int { return int(x.RedFlakyShare*100 + 0.5) }
	if w.RedEpisodes > 0 {
		row.This = strconv.Itoa(pct(w)) + "%"
	}
	if last.RedEpisodes > 0 {
		row.Last = strconv.Itoa(pct(last)) + "%"
	}
	if w.RedEpisodes > 0 && last.RedEpisodes > 0 {
		row.Change = weekChange(int64(pct(w)-pct(last)), " points")
	}
	return row
}

// redGreenRow is the median time from red to green; a week with no episodes
// or none ended shows a dash.
func (w Week) redGreenRow(last Week) WeekRow {
	row := WeekRow{Label: "Median time to green", This: weekDash, Last: weekDash}
	if w.RedToGreen > 0 {
		row.This = Duration(w.RedToGreen)
	}
	if last.RedToGreen > 0 {
		row.Last = Duration(last.RedToGreen)
	}
	if w.RedToGreen > 0 && last.RedToGreen > 0 {
		row.Change = weekChangeText(w.RedToGreen-last.RedToGreen, Duration)
	}
	return row
}

// known reports whether TokensPerMerged shows a number for u.
func (u *WeekUsage) known(merged int) bool {
	return merged > 0 && u.Ran > 0 && (usage.Coverage{Ran: u.Ran, Unknown: u.Unknown}).Enough()
}

// weekChange says how a count moved: "same", "up 2" or "down 1", with unit
// after the number.
func weekChange(diff int64, unit string) string {
	switch {
	case diff > 0:
		return "up " + strconv.FormatInt(diff, 10) + unit
	case diff < 0:
		return "down " + strconv.FormatInt(-diff, 10) + unit
	}
	return "same"
}

// weekChangeText is weekChange for a time, in the words of say.
func weekChangeText(diff time.Duration, say func(time.Duration) string) string {
	switch {
	case diff > 0:
		return "up " + say(diff)
	case diff < 0:
		return "down " + say(-diff)
	}
	return "same"
}

// WeekNothing is the weekly section's sentence when the week has enough
// data and no suggestion holds.
func WeekNothing() string { return "Nothing to change this week." }

// WeekNotEnough is the weekly section's sentence while the week has fewer
// than MinEndedPulls pull requests from agents; soFar is how many.
func WeekNotEnough(soFar int) string {
	return "Not enough yet to suggest changes: it needs at least " + strconv.Itoa(MinEndedPulls) +
		" pull requests from agents in the week. So far: " + strconv.Itoa(soFar) + "."
}

// WeekNoData is the weekly section's sentence before anything was counted.
func WeekNoData() string {
	return "No numbers yet for this week: they show once agents have opened pull requests."
}
