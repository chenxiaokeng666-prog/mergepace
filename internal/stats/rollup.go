package stats

import (
	"sort"
	"strings"
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

// Buckets are the upper bounds of the time-to-merge and test-wait
// histograms (design, "What is stored for the numbers"). A value equal to a
// bound goes in that bound's bucket: exactly 5 minutes is in the first
// bucket, exactly 48 hours in the last bounded one. Values above 48 hours
// go in the extra "more" bucket at the end.
var Buckets = [...]time.Duration{
	5 * time.Minute, 10 * time.Minute, 15 * time.Minute, 20 * time.Minute, 30 * time.Minute, 45 * time.Minute,
	time.Hour, 90 * time.Minute, 2 * time.Hour, 3 * time.Hour, 4 * time.Hour, 6 * time.Hour,
	8 * time.Hour, 12 * time.Hour, 24 * time.Hour, 48 * time.Hour,
}

// Histogram counts values by bucket: entry i for values above Buckets[i-1]
// and at most Buckets[i]; the last entry for values above 48 hours.
type Histogram [len(Buckets) + 1]int

// Add counts d in its bucket. A length below 0 counts as 0.
func (h *Histogram) Add(d time.Duration) {
	h[bucket(d)]++
}

func bucket(d time.Duration) int {
	for i, b := range Buckets {
		if d <= b {
			return i
		}
	}
	return len(Buckets)
}

// Day is one repository's numbers for one UTC day.
type Day struct {
	Repo string    // as spelled by the first pull request seen for it
	Date time.Time // the day's start, 00:00 UTC
	// Seconds is the time in each part on this day, by part name.
	Seconds map[string]float64
	// Started is how many parts of each kind started on this day.
	Started map[string]int
	// TimeToMerge counts the pull requests merged on this day by how long
	// they took, from the first part after pr_opened to the end of the
	// last part.
	TimeToMerge Histogram
	// TestWait counts the tests parts that started on this day by length.
	TestWait Histogram
	// Longest is the longest part of each kind that started on this day, in
	// seconds (its whole length, even when it ran past midnight).
	Longest map[string]float64
	// ReviewPeopleDefault is the review_people parts whose deciding line is
	// "Anything else" (Part.Line default), counted like the other parts.
	// They are also in Seconds, Started and Longest under review_people.
	ReviewPeopleDefault PartTotal

	// Counted on the day a pull request ended (AddCounts), so they add up
	// across days without counting one twice: pull requests reviewed, pull
	// requests changes were asked on, times changes were asked, commits
	// with test results and commits whose tests failed.
	PRsReviewed, PRsChangesAsked, ChangesAsked, CommitsWithResults, CommitsFailed int
	// Counted on the day of the event (AddCounts): test runs on agent pull
	// requests, those stopped by a newer push, and the minutes they ran.
	TestsRuns, TestsStopped int
	TestsStoppedMinutes     float64

	// Counted on the day of the event (AddTaskCounts): tasks taken (not
	// counting takeovers), and claims that ended with no pull request, given
	// back or ran out of time.
	TasksTaken, TasksGivenBack, TasksRanOut int

	// Counted by AddBreaks: merges that broke main (on the day of the
	// main_red), and the seconds main was failing on the day: all of it,
	// and the part after a main_red that names a pull request.
	MainBreaks               int
	MainRedSeconds           float64
	MainRedSecondsAfterMerge float64

	// Counted by AddRuns on the day each run started: runs and visits,
	// those that did nothing or never checked in, and reviewer runs with
	// the gaps between them.
	RunCounts
}

// PartTotal is one kind of part's numbers on a day: seconds in it (split at
// midnight), times it started, and the longest one that started that day.
type PartTotal struct {
	Seconds float64
	Started int
	Longest float64
}

// Waiting is the time on d spent waiting: every part except working and
// unknown, in seconds.
func Waiting(d Day) float64 {
	var s float64
	for name, sec := range d.Seconds {
		if name != PartWorking && name != PartUnknown {
			s += sec
		}
	}
	return s
}

// Average is the average length of part on d, in seconds: its time over the
// times it started (both add up across days and repositories, so callers
// sum those first and never average averages). It is 0 when the part never
// started.
func Average(d Day, part string) float64 {
	n := d.Started[part]
	if n == 0 {
		return 0
	}
	return d.Seconds[part] / float64(n)
}

// dayKey is a repository (lower case) and a day.
type dayKey struct {
	repo string
	date time.Time
}

// tally adds up one Day, keeping times as durations until the end so
// splitting a part over days loses nothing.
type tally struct {
	day   Day
	time  map[string]time.Duration
	deflt time.Duration // review_people parts on the "Anything else" line
}

// Daily adds up pulls' parts per repository and UTC day. Repositories are
// compared ignoring letter case. A part crossing midnight UTC is split
// between the days; it counts as started on the day it started, even when
// it lasted 0 or less (which adds no time). Gaps between parts (a closed
// pull request) add nothing. A day is listed when anything was counted on
// it. The result is sorted by repository, then day.
func Daily(pulls []PullParts, stops ...events.StopPeriod) []Day {
	days := map[dayKey]*tally{}
	names := map[string]string{} // lower case → first spelling
	get := func(repo string, at time.Time) *tally {
		low := strings.ToLower(repo)
		if _, ok := names[low]; !ok {
			names[low] = repo
		}
		k := dayKey{low, dayOf(at)}
		t := days[k]
		if t == nil {
			t = &tally{day: Day{Repo: names[low], Date: k.date, Seconds: map[string]float64{}, Started: map[string]int{}, Longest: map[string]float64{}},
				time: map[string]time.Duration{}}
			days[k] = t
		}
		return t
	}
	for _, p := range pulls {
		for _, part := range p.Parts {
			deflt := part.Name == PartReviewPeople && part.Line == LineDefault
			first := get(p.Repo, part.Start)
			first.day.Started[part.Name]++
			long := max(part.Duration(), 0).Seconds()
			first.day.Longest[part.Name] = max(first.day.Longest[part.Name], long)
			if deflt {
				first.day.ReviewPeopleDefault.Started++
				first.day.ReviewPeopleDefault.Longest = max(first.day.ReviewPeopleDefault.Longest, long)
			}
			if part.Name == PartTests {
				first.day.TestWait.Add(part.Duration())
			}
			for from := part.Start; from.Before(part.End); {
				next := dayOf(from).Add(24 * time.Hour)
				to := part.End
				if next.Before(to) {
					to = next
				}
				t := get(p.Repo, from)
				t.time[part.Name] += to.Sub(from)
				if deflt {
					t.deflt += to.Sub(from)
				}
				from = to
			}
		}
		if took, at, ok := timeToMerge(p, stops); ok {
			get(p.Repo, at).day.TimeToMerge.Add(took)
		}
	}
	out := make([]Day, 0, len(days))
	for _, t := range days {
		for name, d := range t.time {
			t.day.Seconds[name] = d.Seconds()
		}
		t.day.ReviewPeopleDefault.Seconds = t.deflt.Seconds()
		out = append(out, t.day)
	}
	sortDays(out)
	return out
}

// sortDays sorts days by repository (ignoring letter case), then day.
func sortDays(days []Day) {
	sort.Slice(days, func(i, j int) bool {
		a, b := strings.ToLower(days[i].Repo), strings.ToLower(days[j].Repo)
		if a != b {
			return a < b
		}
		return days[i].Date.Before(days[j].Date)
	})
}

// timeToMerge is how long merged pull request p took, from the start of
// its first part after pr_opened (the first that isn't agent, free_task or
// working) to the end of its last part, and when it merged, leaving out
// the stops (hours nothing could merge: paused, or held after a bad merge,
// #5623). ok is false when p isn't merged or has no such part.
func timeToMerge(p PullParts, stops []events.StopPeriod) (took time.Duration, at time.Time, ok bool) {
	if p.Outcome != OutcomeMerged || len(p.Parts) == 0 {
		return 0, time.Time{}, false
	}
	for _, part := range p.Parts {
		switch part.Name {
		case PartAgent, PartFreeTask, PartWorking:
			continue
		}
		end := p.Parts[len(p.Parts)-1].End
		return events.Unstopped(stops, part.Start, end), end, true
	}
	return 0, time.Time{}, false
}

// dayOf is the start (00:00 UTC) of the UTC day t is in.
func dayOf(t time.Time) time.Time {
	y, m, d := t.UTC().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// dayGetter returns a function that finds the Day of a repository (ignoring
// letter case) and UTC day in *days, adding an empty one when there is none.
// The caller sorts *days afterwards.
func dayGetter(days *[]Day) func(repo string, at time.Time) *Day {
	byKey := map[dayKey]int{}
	names := map[string]string{}
	for i, d := range *days {
		low := strings.ToLower(d.Repo)
		byKey[dayKey{low, d.Date}] = i
		if _, ok := names[low]; !ok {
			names[low] = d.Repo
		}
	}
	return func(repo string, at time.Time) *Day {
		low := strings.ToLower(repo)
		if _, ok := names[low]; !ok {
			names[low] = repo
		}
		k := dayKey{low, dayOf(at)}
		i, ok := byKey[k]
		if !ok {
			*days = append(*days, Day{Repo: names[low], Date: k.date, Seconds: map[string]float64{}, Started: map[string]int{}, Longest: map[string]float64{}})
			i = len(*days) - 1
			byKey[k] = i
		}
		return &(*days)[i]
	}
}

// AddRuns counts runs (from Runs, sorted by start) on the day each started,
// adding a Day when there is none (sorted again afterwards). A reviewer
// run's gap is from the repository's previous reviewer run, by any agent.
func AddRuns(days []Day, runs []Run) []Day {
	get := dayGetter(&days)
	prev := map[string]time.Time{} // lower-case repo → last reviewer run's start
	for _, r := range runs {
		low := strings.ToLower(r.Repo)
		last, ok := prev[low]
		get(r.Repo, r.Started).countRun(r, r.Started.Sub(last), ok)
		if r.Role == RoleReviewer {
			prev[low] = r.Started
		}
	}
	sortDays(days)
	return days
}
