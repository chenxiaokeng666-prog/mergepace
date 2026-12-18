package stats

import (
	"reflect"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

// nov is 2026-11-<day> hh:mm UTC.
func nov(day, hh, mm int) time.Time { return time.Date(2026, 11, day, hh, mm, 0, 0, time.UTC) }

func date(day int) time.Time { return nov(day, 0, 0) }

func part(name string, from, to time.Time) Part { return Part{Name: name, Start: from, End: to} }

// hist is a histogram with one count in the bucket of each length.
func hist(lengths ...time.Duration) Histogram {
	var h Histogram
	for _, d := range lengths {
		h.Add(d)
	}
	return h
}

func TestDaily(t *testing.T) {
	const h, m = 3600.0, 60.0
	for _, c := range []struct {
		name  string
		pulls []PullParts
		want  []Day
	}{
		{"a part across midnight", []PullParts{
			{Repo: "acme/app", PR: 1, Outcome: OutcomeMerged, Parts: []Part{part(PartReviewAgent, nov(1, 23, 0), nov(2, 1, 30))}},
		}, []Day{
			{Repo: "acme/app", Date: date(1), Seconds: map[string]float64{PartReviewAgent: 1 * h}, Started: map[string]int{PartReviewAgent: 1}},
			{Repo: "acme/app", Date: date(2), Seconds: map[string]float64{PartReviewAgent: 1.5 * h}, Started: map[string]int{},
				TimeToMerge: hist(150 * time.Minute)},
		}},
		{"a part across two midnights", []PullParts{
			{Repo: "acme/app", PR: 1, Outcome: OutcomeOpen, Parts: []Part{part(PartHeld, nov(1, 22, 0), nov(3, 2, 0))}},
		}, []Day{
			{Repo: "acme/app", Date: date(1), Seconds: map[string]float64{PartHeld: 2 * h}, Started: map[string]int{PartHeld: 1}},
			{Repo: "acme/app", Date: date(2), Seconds: map[string]float64{PartHeld: 24 * h}, Started: map[string]int{}},
			{Repo: "acme/app", Date: date(3), Seconds: map[string]float64{PartHeld: 2 * h}, Started: map[string]int{}},
		}},
		{"two pull requests in the same part on the same day", []PullParts{
			{Repo: "acme/app", PR: 1, Outcome: OutcomeOpen, Parts: []Part{part(PartMerge, nov(1, 9, 0), nov(1, 10, 0))}},
			{Repo: "acme/app", PR: 2, Outcome: OutcomeOpen, Parts: []Part{part(PartMerge, nov(1, 11, 0), nov(1, 11, 30))}},
		}, []Day{
			{Repo: "acme/app", Date: date(1), Seconds: map[string]float64{PartMerge: 1.5 * h}, Started: map[string]int{PartMerge: 2}},
		}},
		{"waiting for the reviewer twice", []PullParts{
			{Repo: "acme/app", PR: 1, Outcome: OutcomeMerged, Parts: []Part{
				part(PartTests, nov(1, 9, 0), nov(1, 9, 10)),
				part(PartReviewAgent, nov(1, 9, 10), nov(1, 9, 40)),
				part(PartFixReview, nov(1, 9, 40), nov(1, 10, 0)),
				part(PartTests, nov(1, 10, 0), nov(1, 10, 5)),
				part(PartReviewAgent, nov(1, 10, 5), nov(1, 10, 25)),
			}},
		}, []Day{
			{Repo: "acme/app", Date: date(1),
				Seconds:  map[string]float64{PartTests: 15 * m, PartReviewAgent: 50 * m, PartFixReview: 20 * m},
				Started:  map[string]int{PartTests: 2, PartReviewAgent: 2, PartFixReview: 1},
				TestWait: hist(10*time.Minute, 5*time.Minute), TimeToMerge: hist(85 * time.Minute)},
		}},
		{"a part of 0 length counts as started", []PullParts{
			{Repo: "acme/app", PR: 1, Outcome: OutcomeOpen, Parts: []Part{
				part(PartTests, nov(1, 9, 0), nov(1, 9, 0)),
				part(PartMerge, nov(1, 9, 0), nov(1, 8, 0)),
			}},
		}, []Day{
			{Repo: "acme/app", Date: date(1), Seconds: map[string]float64{}, Started: map[string]int{PartTests: 1, PartMerge: 1},
				TestWait: hist(0)},
		}},
		{"closed and reopened: the closed gap adds nothing", []PullParts{
			{Repo: "acme/app", PR: 1, Outcome: OutcomeMerged, Reopened: true, Parts: []Part{
				part(PartTests, nov(1, 9, 0), nov(1, 9, 20)),
				part(PartTests, nov(1, 15, 0), nov(1, 15, 20)),
				part(PartMerge, nov(1, 15, 20), nov(1, 16, 0)),
			}},
		}, []Day{
			{Repo: "acme/app", Date: date(1), Seconds: map[string]float64{PartTests: 40 * m, PartMerge: 40 * m},
				Started:  map[string]int{PartTests: 2, PartMerge: 1},
				TestWait: hist(20*time.Minute, 20*time.Minute), TimeToMerge: hist(7 * time.Hour)},
		}},
		{"an open pull request has no time to merge; parts before pr_opened don't count for it", []PullParts{
			{Repo: "acme/app", PR: 1, Outcome: OutcomeOpen, Parts: []Part{
				part(PartAgent, nov(1, 8, 0), nov(1, 8, 30)),
				part(PartWorking, nov(1, 8, 30), nov(1, 9, 0)),
				part(PartUnknown, nov(1, 9, 0), nov(1, 12, 0)),
			}},
			{Repo: "acme/app", PR: 2, Outcome: OutcomeMerged, Parts: []Part{
				part(PartFreeTask, nov(1, 6, 0), nov(1, 7, 0)),
				part(PartWorking, nov(1, 7, 0), nov(1, 9, 0)),
				part(PartUnknown, nov(1, 9, 0), nov(1, 9, 45)),
			}},
		}, []Day{
			{Repo: "acme/app", Date: date(1),
				Seconds:     map[string]float64{PartAgent: 30 * m, PartFreeTask: 1 * h, PartWorking: 2.5 * h, PartUnknown: 3.75 * h},
				Started:     map[string]int{PartAgent: 1, PartFreeTask: 1, PartWorking: 2, PartUnknown: 2},
				TimeToMerge: hist(45 * time.Minute)},
		}},
		{"two repositories differing only in case are one", []PullParts{
			{Repo: "Acme/App", PR: 1, Outcome: OutcomeOpen, Parts: []Part{part(PartHeld, nov(1, 9, 0), nov(1, 10, 0))}},
			{Repo: "acme/app", PR: 2, Outcome: OutcomeOpen, Parts: []Part{part(PartHeld, nov(1, 11, 0), nov(1, 12, 0))}},
			{Repo: "acme/api", PR: 3, Outcome: OutcomeOpen, Parts: []Part{part(PartHeld, nov(2, 9, 0), nov(2, 10, 0))}},
			{Repo: "ACME/APP", PR: 4, Outcome: OutcomeOpen, Parts: []Part{part(PartHeld, nov(1, 6, 0), nov(1, 7, 0))}},
		}, []Day{
			{Repo: "acme/api", Date: date(2), Seconds: map[string]float64{PartHeld: 1 * h}, Started: map[string]int{PartHeld: 1}},
			{Repo: "Acme/App", Date: date(1), Seconds: map[string]float64{PartHeld: 3 * h}, Started: map[string]int{PartHeld: 3}},
		}},
		{"nothing", nil, []Day{}},
	} {
		got := Daily(c.pulls)
		for i := range got {
			got[i].Longest = nil // TestDailyLongest checks it
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\n got  %+v\n want %+v", c.name, got, c.want)
		}
	}
}

func TestHistogramBuckets(t *testing.T) {
	last := len(Buckets)
	for _, c := range []struct {
		d    time.Duration
		want int
	}{
		{-time.Minute, 0},
		{0, 0},
		{5 * time.Minute, 0},
		{5*time.Minute + time.Second, 1},
		{time.Hour, 6},
		{90 * time.Minute, 7},
		{48 * time.Hour, last - 1},
		{48*time.Hour + time.Second, last},
		{30 * 24 * time.Hour, last},
	} {
		var h Histogram
		h.Add(c.d)
		if h[c.want] != 1 {
			t.Errorf("%v: %v, want bucket %d", c.d, h, c.want)
		}
	}
	if len(Histogram{}) != 17 {
		t.Fatalf("%d buckets, want 17 (16 bounds and more)", len(Histogram{}))
	}
}

func TestTimeToMergeBucketEdges(t *testing.T) {
	merged := func(pr int, took time.Duration) PullParts {
		return PullParts{Repo: "acme/app", PR: pr, Outcome: OutcomeMerged, Parts: []Part{part(PartTests, nov(1, 0, 0), nov(1, 0, 0).Add(took))}}
	}
	days := Daily([]PullParts{merged(1, 5*time.Minute), merged(2, 48*time.Hour), merged(3, 49*time.Hour)})
	var sum Histogram
	for _, d := range days {
		for i, n := range d.TimeToMerge {
			sum[i] += n
		}
	}
	var want Histogram
	want[0], want[len(Buckets)-1], want[len(Buckets)] = 1, 1, 1
	if sum != want {
		t.Fatalf("time to merge %v, want %v", sum, want)
	}
	// Each counts on the day it merged.
	if len(days) != 3 || days[0].TimeToMerge[0] != 1 || days[2].Date != date(3) || days[2].TimeToMerge != (Histogram{len(Buckets) - 1: 1, len(Buckets): 1}) {
		t.Fatalf("days: %+v", days)
	}
}

// Hours nothing could merge (paused, or held after a bad merge) aren't time
// to merge: a pull request open 60 hours with 48 of them stopped counts as
// 12 hours (#5623).
func TestTimeToMergeLeavesStoppedHoursOut(t *testing.T) {
	pr := PullParts{Repo: "acme/app", PR: 1, Outcome: OutcomeMerged, Parts: []Part{part(PartTests, nov(1, 0, 0), nov(3, 12, 0))}}
	stops := []events.StopPeriod{{From: nov(1, 6, 0), To: nov(3, 6, 0)}}
	var sum Histogram
	for _, d := range Daily([]PullParts{pr}, stops...) {
		for i, n := range d.TimeToMerge {
			sum[i] += n
		}
	}
	if want := hist(12 * time.Hour); sum != want {
		t.Fatalf("time to merge %v, want 12 hours %v", sum, want)
	}
	// Counted on the day it merged, as before.
	if days := Daily([]PullParts{pr}, stops...); days[len(days)-1].Date != date(3) || days[len(days)-1].TimeToMerge == (Histogram{}) {
		t.Fatalf("days: %+v", days)
	}
}

func TestWaitingAndAverage(t *testing.T) {
	d := Day{
		Seconds: map[string]float64{PartWorking: 1000, PartUnknown: 500, PartTests: 300, PartReviewAgent: 600, PartMerge: 60},
		Started: map[string]int{PartWorking: 1, PartUnknown: 1, PartTests: 3, PartReviewAgent: 2, PartMerge: 1, PartHeld: 0},
	}
	if got := Waiting(d); got != 960 {
		t.Errorf("waiting %v, want 960 (without working and unknown)", got)
	}
	for part, want := range map[string]float64{PartTests: 100, PartReviewAgent: 300, PartMerge: 60, PartHeld: 0, PartFixTests: 0} {
		if got := Average(d, part); got != want {
			t.Errorf("average %s %v, want %v", part, got, want)
		}
	}
	if Waiting(Day{}) != 0 || Average(Day{}, PartTests) != 0 {
		t.Error("an empty day isn't 0")
	}
}

// The longest part of each kind counts on the day it started, with its
// whole length; review_people parts on the "Anything else" line are also
// added up on their own, and one on a risky line isn't.
func TestDailyLongest(t *testing.T) {
	const h, m = 3600.0, 60.0
	people := func(line string, from, to time.Time) Part {
		p := part(PartReviewPeople, from, to)
		p.Line = line
		return p
	}
	days := Daily([]PullParts{
		{Repo: "acme/app", PR: 1, Outcome: OutcomeOpen, Parts: []Part{
			part(PartReviewAgent, nov(1, 9, 0), nov(1, 9, 20)),
			people(LineDefault, nov(1, 9, 20), nov(1, 10, 0)),
			part(PartReviewAgent, nov(1, 10, 0), nov(1, 11, 0)), // the longer of two
			people(LineRisky, nov(1, 11, 0), nov(1, 14, 0)),     // longest review_people, not default
			people(LineDefault, nov(1, 23, 0), nov(2, 2, 0)),    // across midnight
		}},
	})
	if len(days) != 2 {
		t.Fatalf("days: %+v", days)
	}
	d1, d2 := days[0], days[1]
	if d1.Longest[PartReviewAgent] != 1*h || d1.Longest[PartReviewPeople] != 3*h {
		t.Errorf("longest on day 1: %v", d1.Longest)
	}
	if want := (PartTotal{Seconds: 40*m + 1*h, Started: 2, Longest: 3 * h}); d1.ReviewPeopleDefault != want {
		t.Errorf("review_people on the default line, day 1: %+v, want %+v", d1.ReviewPeopleDefault, want)
	}
	if want := (PartTotal{Seconds: 2 * h}); d2.ReviewPeopleDefault != want || len(d2.Longest) != 0 {
		t.Errorf("day 2: %+v longest %v, want %+v and no longest (nothing started)", d2.ReviewPeopleDefault, d2.Longest, want)
	}
	if d1.Seconds[PartReviewPeople] != 40*m+3*h+1*h {
		t.Errorf("review_people seconds, day 1: %v (default parts are counted there too)", d1.Seconds[PartReviewPeople])
	}
}
