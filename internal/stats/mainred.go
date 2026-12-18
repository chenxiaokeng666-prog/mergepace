package stats

import (
	"slices"
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

// MaxRedEpisodes is the most episodes MainRedEpisodes returns: the newest.
const MaxRedEpisodes = 200

// Why main went green again (RedEpisode.Cause).
const (
	CauseFixed    = "fixed"    // a pull request merged while main was red
	CauseFlaky    = "flaky"    // green again with no merge, or a flaky event inside
	CauseReverted = "reverted" // Mergepace reverted a merge inside the episode
	CauseUnknown  = "unknown"  // still red, or nothing says
)

// RedEpisode is one time main's tests were failing: from a MainRed to the
// next MainGreen.
type RedEpisode struct {
	Start time.Time
	// End is zero while main is still red (Open).
	End  time.Time
	Open bool
	// Commit is the first red commit (12 characters); BrokenBy is the pull
	// request that broke it, 0 when the event names none.
	Commit   string
	BrokenBy int
	Cause    string
	// Held are the pull requests the events show were held back by the red
	// (the ones Mergepace updated to run again when main turned green),
	// each once, in order. Empty when the events say none.
	Held []int
}

// MainRedEpisodes reads a repository's saved events (any order) and returns
// one row per red episode, oldest first, the newest MaxRedEpisodes only.
// Two reds in a row are one episode. It reads no service: only evs.
//
// Cause: reverted when an AutoReverted event falls inside; else fixed when
// a pull request merged inside; else flaky when the episode ended with no
// merge, or a Flaky or PRRerunAfterMain event falls inside; else unknown.
// So an open episode with a Flaky event is flaky; unknown means still red
// with nothing saying why.
//
// A PRRerunAfterMain event is written after main turned green: it counts as
// held in the episode that just ended (after its MainGreen, before the next
// MainRed). A pull request held by two episodes is in each one's Held.
func MainRedEpisodes(evs []events.Event, now time.Time) []RedEpisode {
	sorted := slices.Clone(evs)
	slices.SortStableFunc(sorted, func(a, b events.Event) int { return a.At.Compare(b.At) })

	var out []RedEpisode
	var cur *RedEpisode
	var merged, flaky, reverted bool
	finish := func(end time.Time) {
		if cur == nil {
			return
		}
		cur.End, cur.Open = end, end.IsZero()
		switch {
		case reverted:
			cur.Cause = CauseReverted
		case merged:
			cur.Cause = CauseFixed
		case flaky || !cur.Open:
			cur.Cause = CauseFlaky
		default:
			cur.Cause = CauseUnknown
		}
		out = append(out, *cur)
		cur = nil
	}
	for _, e := range sorted {
		if e.At.IsZero() || e.At.After(now) {
			continue
		}
		switch e.Kind {
		case events.MainRed:
			if cur == nil {
				cur = &RedEpisode{Start: e.At, Commit: short(e.Detail), BrokenBy: e.PR}
				merged, flaky, reverted = false, false, false
			}
		case events.MainGreen:
			if cur != nil && e.At.After(cur.Start) {
				finish(e.At)
			}
		case events.PRMerged:
			if cur != nil {
				merged = true
			}
		case events.AutoReverted:
			if cur != nil {
				reverted = true
			}
		case events.Flaky:
			if cur != nil {
				flaky = true
			}
		case events.PRRerunAfterMain:
			// Mergepace records this after main turned green, so with no
			// open episode it belongs to the one that just ended (the
			// last, since the next MainRed has not come yet).
			ep := cur
			if ep == nil && len(out) > 0 {
				ep = &out[len(out)-1]
			}
			if ep == nil {
				break
			}
			if cur != nil {
				flaky = true
			}
			if e.PR > 0 && !slices.Contains(ep.Held, e.PR) {
				ep.Held = append(ep.Held, e.PR)
			}
		}
	}
	finish(time.Time{})
	if len(out) > MaxRedEpisodes {
		out = out[len(out)-MaxRedEpisodes:]
	}
	return out
}

// RedSummary is the numbers for a period of red episodes.
type RedSummary struct {
	// RedPerDay is the red time in each UTC day (keyed by that day's
	// midnight) that had some.
	RedPerDay map[time.Time]time.Duration
	// PerWeek is the episodes that started in each week (keyed by that
	// week's Monday, UTC).
	PerWeek map[time.Time]int
	// Episodes is how many started in the period; FlakyShare is the part of
	// them that were flaky (0 with none).
	Episodes   int
	FlakyShare float64
	// MedianToGreen is the median length of the ended episodes; zero with
	// none.
	MedianToGreen time.Duration
}

// SummarizeRed sums episodes over from..to. Red time counts the part of an
// episode inside the period (a still-open one runs to now); episodes count
// by their start.
func SummarizeRed(eps []RedEpisode, from, to, now time.Time) RedSummary {
	s := RedSummary{RedPerDay: map[time.Time]time.Duration{}, PerWeek: map[time.Time]int{}}
	var lens []time.Duration
	flaky := 0
	for _, e := range eps {
		end := e.End
		if e.Open || end.IsZero() {
			end = now
		}
		lo, hi := e.Start, end
		if lo.Before(from) {
			lo = from
		}
		if hi.After(to) {
			hi = to
		}
		for day := lo.UTC().Truncate(24 * time.Hour); day.Before(hi); day = day.AddDate(0, 0, 1) {
			a, b := day, day.AddDate(0, 0, 1)
			if a.Before(lo) {
				a = lo
			}
			if b.After(hi) {
				b = hi
			}
			if b.After(a) {
				s.RedPerDay[day] += b.Sub(a)
			}
		}
		if e.Start.Before(from) || !e.Start.Before(to) {
			continue
		}
		s.Episodes++
		s.PerWeek[weekStart(e.Start)]++
		if e.Cause == CauseFlaky {
			flaky++
		}
		if !e.Open {
			lens = append(lens, e.End.Sub(e.Start))
		}
	}
	if s.Episodes > 0 {
		s.FlakyShare = float64(flaky) / float64(s.Episodes)
	}
	if n := len(lens); n > 0 {
		slices.Sort(lens)
		if n%2 == 1 {
			s.MedianToGreen = lens[n/2]
		} else {
			s.MedianToGreen = (lens[n/2-1] + lens[n/2]) / 2
		}
	}
	return s
}

// weekStart is the Monday 00:00 UTC of t's week.
func weekStart(t time.Time) time.Time {
	d := t.UTC().Truncate(24 * time.Hour)
	return d.AddDate(0, 0, -((int(d.Weekday()) + 6) % 7))
}
