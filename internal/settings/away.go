package settings

import (
	"errors"
	"fmt"
	"reflect"
	"time"
)

// Away mode (launch design, "A ready-made team (amendment, 2026-11-07)",
// "Away mode"; #861): "I'm away until <date>", at most MaxAwayFor ahead,
// set or ended by any admin. It ends by itself at its date, decided from
// the saved date whenever it is read (Away.On), never by a timer. While it
// is on, only urgent notifications go out (internal/notify, AwayKeeps).
//
// It never makes anything looser: merge rules, budgets and the planner and
// ideas settings don't change. Its two optional choices are stricter and
// use the existing settings, so they show and work as those do: "Pause new
// work" is Pause everything (Paused) with no "until", and "Only people
// merge" is the mode Hand out work (ModeHandOut) when the mode was looser
// (Full). Both stay when away ends: nothing loosens until an admin does it
// (AwayLooser lists what would).

// MaxAwayFor is how far ahead away mode's date may be.
const MaxAwayFor = 60 * 24 * time.Hour

// Away is one "I'm away until <date>": who set it, since when and until
// when, and which stricter choices it made itself.
type Away struct {
	By    string    `json:"by"`
	Since time.Time `json:"since"`
	Until time.Time `json:"until"`
	// Paused: away mode paused everything (Pause new work), where nothing
	// was paused until a person resumes.
	Paused bool `json:"paused,omitempty"`
	// HandOut: away mode set the mode to Hand out work (Only people
	// merge), where it was Full.
	HandOut bool `json:"hand_out,omitempty"`
}

// end is when away mode ends: its Until, never later than MaxAwayFor after
// Since, so a saved date further ahead (not one Mergepace saved) still ends
// in time. A date it can't read (zero, or not after Since) has ended.
func (a *Away) end() time.Time {
	if a.Until.IsZero() || !a.Until.After(a.Since) {
		return a.Since
	}
	if most := a.Since.Add(MaxAwayFor); a.Until.After(most) {
		return most
	}
	return a.Until
}

// On reports whether away mode is in force at now: set, and its date not
// reached. A nil one is never on.
func (a *Away) On(now time.Time) bool {
	return a != nil && now.Before(a.end())
}

// Ended reports whether away mode was set and its date has passed (or it
// was ended early).
func (a *Away) Ended(now time.Time) bool {
	return a != nil && !now.Before(a.end())
}

// Ends is when away mode ends (or ended): the saved date, read as On reads
// it. Zero for nil.
func (a *Away) Ends() time.Time {
	if a == nil {
		return time.Time{}
	}
	return a.end()
}

// clean makes a saved away readable without dropping it: who set it is cut
// or cleared as a pause's is. Its dates are read by On (end), which fails
// closed: a date it can't read has ended, so urgent and other
// notifications go out again.
func (a *Away) clean() *Away {
	if a == nil {
		return nil
	}
	c := *a
	c.By = cleanText(c.By, MaxPauseBy)
	return &c
}

// tooLong refuses away mode set or changed (from was) with a date more
// than MaxAwayFor after it was set: Update checks it, whatever the edit
// did. A saved one is read as ending in time instead (end).
func (a *Away) tooLong(was *Away) error {
	if a == nil || reflect.DeepEqual(a, was) || !a.Until.After(a.Since.Add(MaxAwayFor)) {
		return nil
	}
	return awayTooLong(a.Since)
}

// AwayChoices are the stricter choices made with away mode.
type AwayChoices struct {
	// PauseNewWork pauses everything (Paused, no "until"), which stops
	// merging too.
	PauseNewWork bool
	// OnlyPeopleMerge sets the mode Hand out work (agents take tasks,
	// people merge) when the mode is Full; merge rules stay as they are.
	OnlyPeopleMerge bool
}

// Errors from SetAway.
var (
	ErrAwayPast = errors.New("Pick a date after now for “I'm away until”.")
	// ErrAwayTooLong's text names the latest date allowed (awayTooLong).
	ErrAwayTooLong = errors.New("Away mode lasts at most 60 days.")
)

// awayTooLong is ErrAwayTooLong saying the latest date allowed from now.
func awayTooLong(now time.Time) error {
	return fmt.Errorf("%w Pick a date on or before %s.", ErrAwayTooLong, now.Add(MaxAwayFor).UTC().Format("Mon 2 Jan 2006"))
}

// SetAway sets away mode on st until until, by by, at now, with the
// stricter choices in c, and changes nothing else: never the merge rules,
// budgets, or the planner and ideas settings. A date not after now, or more
// than MaxAwayFor ahead, is refused in plain words and st is left as it was.
// Setting it again while it is on (a new date) keeps the choices it made
// before. A choice already in force (paused until a person resumes, or a
// mode as strict) isn't away's doing, so ending away won't list it.
func SetAway(st *Settings, by string, until time.Time, c AwayChoices, now time.Time) error {
	if !until.After(now) {
		return ErrAwayPast
	}
	if until.After(now.Add(MaxAwayFor)) {
		return awayTooLong(now)
	}
	a := &Away{By: cleanText(by, MaxPauseBy), Since: now.UTC(), Until: until.UTC()}
	if old := st.Away; old != nil {
		// The choices it made before still count while what they set is
		// still in force: ending this one lists them too.
		a.Paused = old.Paused && awayPauseOn(*st, now)
		a.HandOut = old.HandOut && st.ModeNow() == ModeHandOut
	}
	if c.PauseNewWork && !awayPauseOn(*st, now) {
		st.Paused = StricterPause(st.Paused, &Pause{By: a.By, Since: a.Since}, now)
		a.Paused = true
	}
	if c.OnlyPeopleMerge && ModeRank(st.Mode) > ModeRank(ModeHandOut) {
		st.Mode = ModeHandOut
		a.HandOut = true
	}
	st.Away = a
	return nil
}

// awayPauseOn reports whether everything is paused until a person resumes:
// what "Pause new work" sets.
func awayPauseOn(st Settings, now time.Time) bool {
	return st.Paused.On(now) && st.Paused.Until.IsZero()
}

// EndAway ends away mode at now ("I'm back"), keeping the record of what it
// chose so AwayLooser still lists it. Nothing loosens: a pause or mode it
// set stays. It says whether away mode was on.
func EndAway(st *Settings, now time.Time) bool {
	if !st.Away.On(now) {
		return false
	}
	a := *st.Away
	a.Until = now.UTC() // not after Since or not, it has ended (end)
	st.Away = &a
	return true
}

// The lines of "You're back. Looser: …" (AwayLooser).
const (
	AwayLooserResume = "resume new work"
	AwayLooserMerge  = "agents merge again"
)

// AwayLooser is what would get looser once away mode has ended, if an admin
// undid the stricter choices it made: AwayLooserResume while the pause it
// set is still on, AwayLooserMerge while the mode it set is still Hand out
// work. None while away mode is on, when it made no choice, or when what it
// set was changed since.
func (st Settings) AwayLooser(now time.Time) []string {
	if !st.Away.Ended(now) {
		return nil
	}
	var out []string
	if st.Away.Paused && awayPauseOn(st, now) {
		out = append(out, AwayLooserResume)
	}
	if st.Away.HandOut && st.ModeNow() == ModeHandOut {
		out = append(out, AwayLooserMerge)
	}
	return out
}

// AwayOn is the away mode in force at now, else nil.
func (st Settings) AwayOn(now time.Time) *Away {
	if st.Away.On(now) {
		return st.Away
	}
	return nil
}
