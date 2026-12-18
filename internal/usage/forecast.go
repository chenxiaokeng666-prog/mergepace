package usage

import (
	"strconv"
	"time"
)

// Kinds of budget window.
const (
	WindowRolling = "rolling" // the last Hours hours
	WindowFixed   = "fixed"   // resets each day, or each week, at a time (UTC)
)

// Window is when a budget counts. Fixed windows reset every day at Hour:Minute
// UTC, or, when Weekly, every Weekday at that time.
type Window struct {
	Kind    string // WindowRolling or WindowFixed
	Hours   int    // rolling: 1 to 168
	Weekly  bool   // fixed: each week on Weekday (else each day)
	Weekday time.Weekday
	Hour    int
	Minute  int
}

// Budget is an amount of usage (tokens) over a window.
type Budget struct {
	Amount int64
	Window Window
}

// HourUsage is the usage reported in the hour that starts at Hour.
type HourUsage struct {
	Hour   time.Time
	Tokens int64
}

// Projection is where a budget is heading at the current pace.
type Projection struct {
	// RunsOut is when the budget is used up at this pace; set only when
	// that is before Resets (and so only then is there a Sentence).
	RunsOut  time.Time
	Resets   time.Time
	Sentence string
}

// Runs reports whether the budget runs out before it resets.
func (f Projection) Runs() bool { return !f.RunsOut.IsZero() }

// Reset is the next time the window resets after now. A rolling window has
// no reset: it is when everything counted now has aged out (now + Hours).
// An unknown window kind counts as a rolling day (fail closed would mean a
// short horizon, so the shortest that still shows a forecast).
func (w Window) Reset(now time.Time) time.Time {
	now = now.UTC()
	if w.Kind != WindowFixed {
		h := w.Hours
		if h < 1 {
			h = 24
		}
		return now.Add(time.Duration(h) * time.Hour)
	}
	next := time.Date(now.Year(), now.Month(), now.Day(), w.Hour, w.Minute, 0, 0, time.UTC)
	if w.Weekly {
		next = next.AddDate(0, 0, (int(w.Weekday)-int(now.Weekday())+7)%7)
	}
	if !next.After(now) {
		if w.Weekly {
			next = next.AddDate(0, 0, 7)
		} else {
			next = next.AddDate(0, 0, 1)
		}
	}
	return next
}

// start is when the window now in progress began.
func (w Window) start(now time.Time) time.Time {
	now = now.UTC()
	if w.Kind != WindowFixed {
		h := w.Hours
		if h < 1 {
			h = 24
		}
		return now.Add(-time.Duration(h) * time.Hour)
	}
	next := w.Reset(now)
	if w.Weekly {
		return next.AddDate(0, 0, -7)
	}
	return next.AddDate(0, 0, -1)
}

// paceHours is how far back the average is taken: the last hour for windows
// of 5 hours or less, else the last 24 hours.
func (w Window) paceHours() int {
	if w.Kind != WindowFixed && w.Hours >= 1 && w.Hours <= 5 {
		return 1
	}
	return 24
}

func (w Window) noun() string {
	switch {
	case w.Kind == WindowFixed && w.Weekly:
		return "this week's budget"
	case w.Kind == WindowFixed:
		return "today's budget"
	case w.Hours >= 1 && w.Hours != 24:
		return "this " + strconv.Itoa(w.Hours) + "-hour budget"
	}
	return "this 24-hour budget"
}

// Forecast projects the budget to its reset: the average usage per hour over
// the last 24 hours (the last hour for windows of 5 hours or less), on top of
// what is already counted in the window plus reserved. It returns a
// Projection with no RunsOut unless the budget runs out before the reset, and
// nothing at all (the zero value) when there is no usage to go on, the
// amount isn't above zero, or the pace is zero. Only the whole hours before the
// current one count towards the pace (the hour in progress is still partial);
// the period's hours with no report count as zero.
func Forecast(b Budget, usageByHour []HourUsage, reserved int64, now time.Time) Projection {
	now = now.UTC()
	reset := b.Window.Reset(now)
	if b.Amount <= 0 || len(usageByHour) == 0 {
		return Projection{}
	}
	thisHour := now.Truncate(time.Hour)
	paceFrom := thisHour.Add(-time.Duration(b.Window.paceHours()) * time.Hour)
	winFrom := b.Window.start(now)
	var pace, inWindow int64
	for _, u := range usageByHour {
		if u.Tokens <= 0 || u.Hour.After(now) {
			continue
		}
		h := u.Hour.UTC()
		if !h.Before(winFrom) {
			inWindow += u.Tokens
		}
		if !h.Before(paceFrom) && h.Before(thisHour) {
			pace += u.Tokens
		}
	}
	if pace <= 0 {
		return Projection{}
	}
	if reserved < 0 {
		reserved = 0
	}
	perHour := float64(pace) / float64(b.Window.paceHours())
	left := float64(b.Amount - inWindow - reserved)
	f := Projection{Resets: reset}
	runsOut := now
	if left > 0 {
		// Compare in hours first: a huge budget at a tiny pace would
		// overflow a Duration and wrap to a time in the past.
		hoursLeft := left / perHour
		if hoursLeft >= reset.Sub(now).Hours() {
			return f
		}
		runsOut = now.Add(time.Duration(hoursLeft * float64(time.Hour)))
	}
	if !runsOut.Before(reset) {
		return f
	}
	f.RunsOut = runsOut
	f.Sentence = "At this pace " + b.Window.noun() + " runs out " + runsOut.Format("Mon 15:04") +
		" (it resets " + reset.Format("Mon 15:04") + ")."
	return f
}
