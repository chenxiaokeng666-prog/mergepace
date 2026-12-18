package stats

// The daily roll-up of the facts the flow suggestions read
// (docs/design/stats/README.md, "Flow suggestions (amendment, 2026-12-12)";
// #6464): folder waits, merge trains formed and skipped, deploys and the
// time test runs waited for a test machine. It reads only recorded events
// (internal/events/flowfacts.go), so a restart or another server copy rolls
// up the same numbers; the rows are saved with the other stats rows on
// each refresh (FlowStore).

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

// MaxFlowFolders is the most folders a FlowDay keeps waits for: the
// folders with the most waits, then by name.
const MaxFlowFolders = 20

// FlowDay is one repository's flow facts for one UTC day.
type FlowDay struct {
	Repo string
	Date time.Time // the day's start, 00:00 UTC
	// FolderWaits is how many folder waits started on this day (a pull
	// request held because another one in its folder goes first);
	// FolderWaitSeconds is their whole length (a wait still going counts
	// up to now) and FolderWaitLongest the longest of them, in seconds.
	FolderWaits       int
	FolderWaitSeconds float64
	FolderWaitLongest float64
	// Folders counts those waits by folder ("-": the whole repository),
	// at most MaxFlowFolders of them.
	Folders map[string]int
	// TrainsFormed is how many merge trains formed on this day.
	TrainsFormed int
	// TrainSkipped counts, by reason code (events.TrainSkipCodes), the
	// hours of this day in which a train could have formed and didn't.
	TrainSkipped map[string]int
	// Deploys is how many default-branch commits were deployed.
	Deploys int
	// TestRunsQueued is how many test runs had their first job start on
	// this day; QueuedSeconds is how long they waited for a test machine
	// in all, and QueuedLongest the longest wait, in seconds.
	TestRunsQueued int
	QueuedSeconds  float64
	QueuedLongest  float64
}

// FlowStore is what a WorkerStore may also offer: saving the flow facts'
// daily rows. Without it, a refresh saves none.
type FlowStore interface {
	// SaveFlowDays saves repo's days as upserts, one row per day.
	SaveFlowDays(ctx context.Context, repo string, days []FlowDay, now time.Time) error
}

// saveFlow rolls up repo's flow facts from evs for today and yesterday and
// saves them, when the store keeps them. The caller holds repo's lock.
func (w *Worker) saveFlow(ctx context.Context, repo string, evs []Event, now time.Time) error {
	fs, ok := w.Store.(FlowStore)
	if !ok {
		return nil
	}
	u := now.UTC()
	from := time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -1)
	var days []FlowDay
	for _, d := range FlowDays(repo, evs, now) {
		if !d.Date.Before(from) {
			days = append(days, d)
		}
	}
	if len(days) == 0 {
		return nil
	}
	return fs.SaveFlowDays(ctx, repo, days, now)
}

// FlowDays rolls up repo's flow facts from evs, as of now, one FlowDay per
// UTC day that has any, oldest first. Events after now are left out.
// Repeats (from another server copy, or a redelivery) count once: a wait
// starts at its pull request's first "on" while none is open; a train by
// its number; a skip by its code and hour; a deploy by its commit; a test
// run by its ID and attempt, at its earliest start.
//
// A folder wait ends at its pull request's next folder_wait "off", new
// push, merge or close, whichever comes first; one still open counts up to
// now. It counts on the day it started, with its whole length.
func FlowDays(repo string, evs []Event, now time.Time) []FlowDay {
	sorted := slices.Clone(evs)
	slices.SortStableFunc(sorted, func(a, b Event) int {
		return cmp.Or(a.At.Compare(b.At), cmp.Compare(a.ID, b.ID))
	})
	byDay := map[time.Time]*FlowDay{}
	day := func(at time.Time) *FlowDay {
		k := dayOf(at)
		d, ok := byDay[k]
		if !ok {
			d = &FlowDay{Repo: repo, Date: k, Folders: map[string]int{}, TrainSkipped: map[string]int{}}
			byDay[k] = d
		}
		return d
	}

	type wait struct {
		start  time.Time
		folder string
	}
	open := map[int]*wait{}
	endWait := func(pr int, at time.Time) {
		w := open[pr]
		if w == nil {
			return
		}
		delete(open, pr)
		secs := max(at.Sub(w.start).Seconds(), 0)
		d := day(w.start)
		d.FolderWaits++
		d.FolderWaitSeconds += secs
		d.FolderWaitLongest = max(d.FolderWaitLongest, secs)
		d.Folders[w.folder]++
	}
	trains := map[int]bool{}
	skips := map[string]bool{}
	deploys := map[string]bool{}
	type runKey struct {
		run     int64
		attempt int
	}
	runs := map[runKey]bool{}

	for _, e := range sorted {
		if e.At.After(now) {
			continue
		}
		switch e.Kind {
		case events.FolderWait:
			_, _, folder, on, ok := events.ParseFolderWait(e.Detail)
			if !ok || e.PR <= 0 {
				continue
			}
			if !on {
				endWait(e.PR, e.At)
			} else if open[e.PR] == nil {
				open[e.PR] = &wait{start: e.At, folder: folder}
			}
		case events.PRPushed, events.PRMerged, events.PRClosed:
			endWait(e.PR, e.At)
		case events.TrainFormed:
			n, _, ok := events.ParseTrainFormed(e.Detail)
			if !ok || trains[n] {
				continue
			}
			trains[n] = true
			day(e.At).TrainsFormed++
		case events.TrainSkipped:
			code := events.TrainSkipCode(strings.TrimSpace(e.Detail))
			k := code + " " + events.TrainSkipHour(e.At).Format(time.RFC3339)
			if skips[k] {
				continue
			}
			skips[k] = true
			day(e.At).TrainSkipped[code]++
		case events.Deployed:
			c := strings.ToLower(strings.TrimSpace(e.Detail))
			if c == "" || c == "-" || deploys[c] {
				continue
			}
			deploys[c] = true
			day(e.At).Deploys++
		case events.TestQueued:
			run, attempt, waited, ok := events.ParseTestQueued(e.Detail)
			k := runKey{run, attempt}
			if !ok || runs[k] {
				continue // sorted by time: the first one seen is the earliest start
			}
			runs[k] = true
			d := day(e.At)
			secs := waited.Seconds()
			d.TestRunsQueued++
			d.QueuedSeconds += secs
			d.QueuedLongest = max(d.QueuedLongest, secs)
		}
	}
	for _, pr := range slices.Sorted(maps.Keys(open)) {
		endWait(pr, now)
	}

	out := make([]FlowDay, 0, len(byDay))
	for _, d := range byDay {
		d.Folders = topFolders(d.Folders)
		out = append(out, *d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Date.Before(out[j].Date) })
	return out
}

// topFolders keeps the MaxFlowFolders folders with the most waits (by name
// on a tie).
func topFolders(m map[string]int) map[string]int {
	if len(m) <= MaxFlowFolders {
		return m
	}
	names := slices.SortedFunc(maps.Keys(m), func(a, b string) int {
		return cmp.Or(cmp.Compare(m[b], m[a]), strings.Compare(a, b))
	})
	out := make(map[string]int, MaxFlowFolders)
	for _, f := range names[:MaxFlowFolders] {
		out[f] = m[f]
	}
	return out
}
