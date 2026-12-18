package usage

// Alerts (docs/design/usage/README.md, "Alerts"; #318): problems shown
// first, and read at GET /api/v1/alerts so an existing daily summary can
// include them. Alerts is pure: the caller reads the numbers, this file
// decides from them alone.

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

// Alert kinds.
const (
	// AlertSpike: a day's usage over twice the median of the days before.
	AlertSpike = "usage_spike"
	// AlertRunaway: runs over a limit, one alert per cause (Cause).
	AlertRunaway = "runaway_run"
	// AlertSameFailure: the same test run failed on two commits in a row
	// of one pull request.
	AlertSameFailure = "same_failure"
	// AlertGivenBack: the same task was given back twice.
	AlertGivenBack = "given_back_twice"
	// AlertReviewRounds: a task reached "Most review rounds" and is set
	// aside (#316).
	AlertReviewRounds = "too_many_review_rounds"
)

// A runaway run's causes, each its own alert ("grouped by cause").
const (
	CauseRunLimit    = "run_limit"   // over its most usage per run
	CauseReservation = "reservation" // over 3 times what it reserved
	CauseHours       = "hours"       // over 3 hours
	CauseSharedCap   = "shared_cap"  // a report over the per-run cap on shared budgets
)

// The alerts' thresholds.
const (
	// SpikeTimes: a day is a spike over this many times the median.
	SpikeTimes = 2
	// SpikeDays is how many days before a day its median is taken over,
	// and SpikeReported how many of them need reports for it to count.
	SpikeDays     = 14
	SpikeReported = 7
	// RunawayTimes: a run over this many times what it reserved.
	RunawayTimes = 3
	// RunawayLength: a run going on longer than this.
	RunawayLength = 3 * time.Hour
	// AlertKeep is how long a one-off event's alert stays after it.
	AlertKeep = 24 * time.Hour
	// AlertLookback is how far back the events and runs alerts are made
	// from are read: anything older has gone away (AlertKeep) or is too
	// old to act on.
	AlertLookback = 7 * 24 * time.Hour
	// AlertRunsListed caps the runs, reports and other references one
	// alert lists; Count is always complete.
	AlertRunsListed = 20
)

// AlertNumbers are one repository's facts the alerts are made from.
type AlertNumbers struct {
	// Days are the usage by UTC day: today, and at least the SpikeDays
	// days before yesterday. A day not listed has no reports.
	Days []DayUsage
	// Runs are the runs of the last AlertLookback.
	Runs []RunNumbers
	// Events are the repository's events of the last AlertLookback, in
	// any order: test runs, pushes, pull requests and claims are read.
	Events []events.Event
	// SetAside are the ready tasks set aside after "Most review rounds"
	// (#316), in any order.
	SetAside []SetAsideTask
}

// SetAsideTask is a ready task set aside after too many review rounds.
type SetAsideTask struct {
	Task string
	// Rounds is how many it had since a person last handed it out again;
	// Since when the newest of them was asked.
	Rounds int
	Since  time.Time
}

// DayUsage is one UTC day's usage.
type DayUsage struct {
	Day   time.Time // any time in the UTC day
	Usage float64
	// Reported: some run that day reported usage. A day without is not
	// known, never 0.
	Reported bool
}

// RunNumbers is one run's facts for the runaway alert.
type RunNumbers struct {
	ID string // the start ID, or the visit's name
	// Started is when it started; Ended its last call or final report
	// (zero: never called in).
	Started, Ended time.Time
	// Used is its usage, when Known.
	Used  float64
	Known bool
	// Limit is the most usage per run set for its role (0: none).
	Limit int64
	// Reserved is the high ends of all its reservations (0: none).
	Reserved float64
	// SharedCap is the most it may add to shared budgets above the
	// repository (0 or NoCap: no shared budget, or no cap), and Report the
	// stored report over it, for "Ignore this report" (0: not known).
	SharedCap float64
	Report    int64
}

// Alert is one problem. Refs are numbers and Mergepace's own names only:
// a test run's name (Name) is the code host's, outside text, and never
// put in Sentence.
type Alert struct {
	Kind  string `json:"kind"`
	Cause string `json:"cause,omitempty"`
	// Sentence says it in plain words, with what to do.
	Sentence string `json:"sentence"`
	// Since is when it started; Until, for a one-off event, when it goes
	// away (nil: while its cause lasts).
	Since time.Time  `json:"since"`
	Until *time.Time `json:"until,omitempty"`
	// Day is the spike's UTC day (2026-11-21).
	Day string `json:"day,omitempty"`
	// Usage and Median: the spike's day and the usual day.
	Usage  int64 `json:"usage,omitempty"`
	Median int64 `json:"median,omitempty"`
	// PR and Name: the pull request and test run that failed twice.
	PR   int    `json:"pr,omitempty"`
	Name string `json:"name,omitempty"`
	// Task: the task given back twice.
	Task string `json:"task,omitempty"`
	// Count is how many runs (or give-backs) it is about; Runs lists up to
	// AlertRunsListed of them, Reports the stored reports to look at, with
	// "Ignore this report" on the Report page.
	Count   int      `json:"count,omitempty"`
	Runs    []string `json:"runs,omitempty"`
	Reports []int64  `json:"reports,omitempty"`
}

// AboutUsage says whether alerts of kind are about usage: on a public
// repository those are shown only to people with write access ("Who sees
// usage").
func AboutUsage(kind string) bool {
	return kind == AlertSpike || kind == AlertRunaway
}

// Alerts are the repository's alerts as of now, from n: each goes away
// when its cause ends, a one-off event's AlertKeep after it. Usage spikes
// come first, then runaway runs, the same failure, tasks given back and
// tasks set aside after too many review rounds; within a kind, the newest
// first.
func Alerts(n AlertNumbers, now time.Time) []Alert {
	var out []Alert
	if a, ok := spike(n.Days, now); ok {
		out = append(out, a)
	}
	out = append(out, runaway(n.Runs, now)...)
	evs := sortedEvents(n.Events, now)
	out = append(out, sameFailure(evs)...)
	out = append(out, givenBack(evs, now)...)
	out = append(out, reviewRounds(n.SetAside)...)
	return out
}

// reviewRounds is one alert per task set aside after too many review
// rounds, the newest first: it lasts while the task is set aside and ready
// (a person handing it out again, or the task being done, ends it).
func reviewRounds(list []SetAsideTask) []Alert {
	out := make([]Alert, 0, len(list))
	for _, t := range list {
		if t.Task == "" || t.Rounds <= 0 {
			continue
		}
		// Only an issue's number goes in the sentence: another ref (a
		// branch name) is the field's alone.
		name := "A task"
		if _, err := strconv.Atoi(strings.TrimPrefix(t.Task, "#")); err == nil && strings.HasPrefix(t.Task, "#") {
			name = t.Task
		}
		out = append(out, Alert{Kind: AlertReviewRounds, Since: t.Since, Task: t.Task, Count: t.Rounds,
			Sentence: fmt.Sprintf("%s had %d review rounds, so it is set aside and no agent gets it: split it into smaller tasks, fix it yourself, or hand it out again.", name, t.Rounds)})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Since.After(out[j].Since) })
	return out
}

// dayOf is t's UTC day.
func dayOf(t time.Time) time.Time {
	y, m, d := t.UTC().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// spike is the usage spike of today or, failing that, yesterday: that
// day's usage over SpikeTimes the median of the SpikeDays days before it,
// counting only days with reports, at least SpikeReported of them. It
// stays until AlertKeep after the day ends.
func spike(days []DayUsage, now time.Time) (Alert, bool) {
	byDay := map[time.Time]DayUsage{}
	for _, d := range days {
		k := dayOf(d.Day)
		x := byDay[k]
		x.Day, x.Usage, x.Reported = k, x.Usage+d.Usage, x.Reported || d.Reported
		byDay[k] = x
	}
	today := dayOf(now)
	for _, day := range []time.Time{today, today.AddDate(0, 0, -1)} {
		d, ok := byDay[day]
		until := day.AddDate(0, 0, 1).Add(AlertKeep)
		if !ok || !d.Reported || !now.Before(until) {
			continue
		}
		var before []float64
		for i := 1; i <= SpikeDays; i++ {
			if x, ok := byDay[day.AddDate(0, 0, -i)]; ok && x.Reported {
				before = append(before, x.Usage)
			}
		}
		if len(before) < SpikeReported {
			continue
		}
		med := median(before)
		if med <= 0 || d.Usage <= SpikeTimes*med {
			continue
		}
		return Alert{
			Kind: AlertSpike, Since: day, Until: &until, Day: day.Format(time.DateOnly),
			Usage: Ceil(d.Usage), Median: Ceil(med),
			Sentence: fmt.Sprintf("Usage on %s was about %s, over twice a usual day (about %s): check the runs that day on the Report.",
				day.Format(time.DateOnly), Short(Ceil(d.Usage)), Short(Ceil(med))),
		}, true
	}
	return Alert{}, false
}

// median of a non-empty list.
func median(list []float64) float64 {
	s := append([]float64(nil), list...)
	sort.Float64s(s)
	if len(s)%2 == 1 {
		return s[len(s)/2]
	}
	return (s[len(s)/2-1] + s[len(s)/2]) / 2
}

// runawayCauses are the causes in the order their alerts come.
var runawayCauses = []string{CauseRunLimit, CauseSharedCap, CauseReservation, CauseHours}

// causes are the runaway causes run r has.
func (r RunNumbers) causes() []string {
	var out []string
	if r.Known && r.Limit > 0 && r.Used > float64(r.Limit) {
		out = append(out, CauseRunLimit)
	}
	if r.Known && r.SharedCap > 0 && r.SharedCap != NoCap && r.Used > r.SharedCap {
		out = append(out, CauseSharedCap)
	}
	if r.Known && r.Reserved > 0 && r.Used > RunawayTimes*r.Reserved {
		out = append(out, CauseReservation)
	}
	// Only a run that called in has a length: a start that never did
	// isn't known to be running.
	if !r.Ended.IsZero() && !r.Started.IsZero() && r.Ended.Sub(r.Started) > RunawayLength {
		out = append(out, CauseHours)
	}
	return out
}

// runaway is one alert per cause for the runs that have it, each run's
// part staying until AlertKeep after its last call (a run still calling
// keeps it).
func runaway(runs []RunNumbers, now time.Time) []Alert {
	groups := map[string]*Alert{}
	list := append([]RunNumbers(nil), runs...)
	// Newest first, so the runs listed are the latest.
	sort.SliceStable(list, func(i, j int) bool { return list[i].Started.After(list[j].Started) })
	for _, r := range list {
		last := r.Ended
		if last.IsZero() {
			last = r.Started
		}
		until := last.Add(AlertKeep)
		if r.Started.After(now) || !now.Before(until) {
			continue
		}
		for _, c := range r.causes() {
			g := groups[c]
			if g == nil {
				g = &Alert{Kind: AlertRunaway, Cause: c, Since: r.Started, Until: &time.Time{}}
				groups[c] = g
			}
			g.Count++
			if r.Started.Before(g.Since) {
				g.Since = r.Started
			}
			if until.After(*g.Until) {
				*g.Until = until
			}
			if len(g.Runs) < AlertRunsListed {
				g.Runs = append(g.Runs, r.ID)
			}
			if c == CauseSharedCap && r.Report > 0 && len(g.Reports) < AlertRunsListed {
				g.Reports = append(g.Reports, r.Report)
			}
		}
	}
	var out []Alert
	for _, c := range runawayCauses {
		g := groups[c]
		if g == nil {
			continue
		}
		g.Sentence = runawaySentence(c, g.Count)
		out = append(out, *g)
	}
	return out
}

// runs is "1 run" or "3 runs".
func runs(n int) string {
	if n == 1 {
		return "1 run"
	}
	return strconv.Itoa(n) + " runs"
}

func runawaySentence(cause string, n int) string {
	verb := map[bool]string{true: "was", false: "were"}[n == 1]
	switch cause {
	case CauseRunLimit:
		return fmt.Sprintf("%s went over the most usage per run: check what %s doing, or make the task smaller.", runs(n), map[bool]string{true: "it was", false: "they were"}[n == 1])
	case CauseSharedCap:
		return fmt.Sprintf("%s reported more than one run may add to shared budgets: check the report on the Report page, and press “Ignore this report” if it is wrong.", runs(n))
	case CauseReservation:
		return fmt.Sprintf("%s used over 3 times what %s expected to: check the task was clear, or split it.", runs(n), map[bool]string{true: "it was", false: "they were"}[n == 1])
	default:
		return fmt.Sprintf("%s %s going for over 3 hours: check %s not stuck.", runs(n), verb, map[bool]string{true: "it is", false: "they are"}[n == 1])
	}
}

// sortedEvents are evs up to now, oldest first (stable for equal times).
func sortedEvents(evs []events.Event, now time.Time) []events.Event {
	out := make([]events.Event, 0, len(evs))
	for _, e := range evs {
		if !e.At.After(now) {
			out = append(out, e)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out
}

// testRun reads a pull request's test_run Detail, "<name> <conclusion>
// <minutes>", from the right: the name may hold spaces.
func testRun(detail string) (name, conclusion string, ok bool) {
	d := strings.TrimSpace(detail)
	i := strings.LastIndexByte(d, ' ')
	if i < 0 {
		return "", "", false
	}
	if _, err := strconv.Atoi(d[i+1:]); err != nil {
		return "", "", false
	}
	d = d[:i]
	j := strings.LastIndexByte(d, ' ')
	if j <= 0 {
		return "", "", false
	}
	return d[:j], d[j+1:], true
}

// failed says whether a test run's conclusion is a failure.
func failed(conclusion string) bool {
	return conclusion == "failure" || conclusion == "timed_out"
}

// sameFailure is one alert per open pull request and test run whose
// latest result failed on its latest commit with one and on the commit
// before: it goes away when that run passes, or the pull request merges
// or closes.
func sameFailure(evs []events.Event) []Alert {
	type result struct {
		head   int
		failed bool
		at     time.Time
	}
	type key struct {
		pr   int
		name string
	}
	heads := map[int]int{}       // pull request → its commit's number
	closed := map[int]bool{}     // merged or closed
	last := map[key][2]*result{} // the latest result on the latest two commits with one
	order := []key{}             // in the order first seen
	for _, e := range evs {
		if e.PR <= 0 {
			continue
		}
		switch e.Kind {
		case events.PROpened, events.PRReopened:
			closed[e.PR] = false
		case events.PRPushed:
			heads[e.PR]++
		case events.PRMerged, events.PRClosed:
			closed[e.PR] = true
		case events.TestRun:
			name, conclusion, ok := testRun(e.Detail)
			if !ok {
				continue
			}
			k := key{e.PR, name}
			pair, seen := last[k]
			if !seen {
				order = append(order, k)
			}
			r := &result{head: heads[e.PR], failed: failed(conclusion), at: e.At}
			switch {
			case pair[0] != nil && pair[0].head == r.head:
				pair[0] = r // a later result on the same commit wins
			default:
				pair[1], pair[0] = pair[0], r
			}
			last[k] = pair
		}
	}
	var out []Alert
	for _, k := range order {
		pair := last[k]
		cur, before := pair[0], pair[1]
		if closed[k.pr] || cur == nil || before == nil || !cur.failed || !before.failed || before.head != cur.head-1 {
			continue
		}
		out = append(out, Alert{
			Kind: AlertSameFailure, Since: cur.at, PR: k.pr, Name: k.name,
			Sentence: fmt.Sprintf("The same tests failed on two commits in a row of pull request #%d: look at the failing test rather than pushing again.", k.pr),
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Since.After(out[j].Since) })
	return out
}

// handOff is how long after a claim is given back a pull request naming
// its task still makes it a hand-off, not a give-back (the code host's
// webhook can come after the claim is given back), as the stats count it.
const handOff = time.Hour

// givenBack is one alert per task given back twice or more since it last
// got a pull request or was done: a claim given back (not taken over)
// while the task had no open pull request and got none during the claim
// or within handOff after. It goes away AlertKeep after the latest
// give-back, or when the task gets a pull request or is done.
func givenBack(evs []events.Event, now time.Time) []Alert {
	type state struct {
		granted bool
		at      time.Time // the claim's grant
		backs   []time.Time
	}
	byTask := map[string]*state{}
	var order []string
	openPR := map[int]string{} // an agent's open pull request → its task
	opened := map[string][]time.Time{}
	for _, e := range evs {
		if e.Kind == events.PROpened && e.Task != "" && !strings.HasPrefix(e.Detail, "person ") {
			opened[e.Task] = append(opened[e.Task], e.At)
		}
	}
	// openedIn says whether task got an agent pull request in [from, to].
	openedIn := func(task string, from, to time.Time) bool {
		for _, at := range opened[task] {
			if !at.Before(from) && !at.After(to) {
				return true
			}
		}
		return false
	}
	hasOpen := func(task string) bool {
		for _, t := range openPR {
			if t == task {
				return true
			}
		}
		return false
	}
	for _, e := range evs {
		switch e.Kind {
		case events.PROpened, events.PRReopened:
			if e.Task != "" && e.PR > 0 && !strings.HasPrefix(e.Detail, "person ") {
				openPR[e.PR] = e.Task
				if st := byTask[e.Task]; st != nil {
					st.backs = nil
				}
			}
			continue
		case events.PRMerged, events.PRClosed:
			delete(openPR, e.PR)
			continue
		}
		if e.Task == "" {
			continue
		}
		st := byTask[e.Task]
		if st == nil {
			st = &state{}
			byTask[e.Task] = st
			order = append(order, e.Task)
		}
		switch e.Kind {
		case events.ClaimGranted:
			st.granted, st.at = true, e.At
		case events.ClaimReleased:
			takeover := strings.HasPrefix(strings.ToLower(strings.TrimSpace(e.Detail)), "takeover")
			if st.granted && !takeover && !hasOpen(e.Task) && !openedIn(e.Task, st.at, e.At.Add(handOff)) {
				st.backs = append(st.backs, e.At)
			}
			st.granted = false
		case events.ClaimExpired:
			st.granted = false
		case events.ClaimDone, events.TaskDone, events.TaskClosed, events.TaskRemoved:
			st.granted, st.backs = false, nil
		}
	}
	var out []Alert
	for _, task := range order {
		st := byTask[task]
		if len(st.backs) < 2 {
			continue
		}
		latest := st.backs[len(st.backs)-1]
		until := latest.Add(AlertKeep)
		if !now.Before(until) {
			continue
		}
		out = append(out, Alert{
			Kind: AlertGivenBack, Since: st.backs[1], Until: &until, Task: task, Count: len(st.backs),
			Sentence: fmt.Sprintf("Task %s was given back %d times without a pull request: make it clearer or smaller, or answer what the agents asked.", task, len(st.backs)),
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Since.After(out[j].Since) })
	return out
}
