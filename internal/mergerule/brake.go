package mergerule

import (
	"fmt"
	"time"
)

// The brake on merging (docs/design/trust/README.md, section 3): settings
// that limit how fast and when merges happen, whatever the rules allow.
// They sit beside the rules in merge.* (merge.max_per_hour,
// merge.stop_after_break, merge.fresh_base); the zero values are the defaults. What the
// brake decides from (main's tests, recent merges) is read elsewhere.

// Choices of merge.stop_after_break, stricter first.
const (
	StopUntilPerson = "until_person" // stopped until a person presses "Resume merging"
	StopUntilGreen  = "until_green"  // ... or main is green again for BreakGreenFor (the default)
	StopOff         = "off"          // a bad merge doesn't stop merging (main red still does)
)

// Limits and defaults of the brake.
const (
	// DefaultMaxPerHour is merge.max_per_hour when it isn't set.
	DefaultMaxPerHour = 30
	// MaxMaxPerHour is the highest merge.max_per_hour.
	MaxMaxPerHour = 1000
	// BreakWithin: red main this soon after a merge makes it a bad merge.
	BreakWithin = 30 * time.Minute
	// BreakGreenFor: with until_green, a stop ends after main has been
	// green this long.
	BreakGreenFor = 30 * time.Minute
)

// MergesPerHour is merge.max_per_hour in force: DefaultMaxPerHour when it
// isn't set. A value out of range (saved by a newer copy, or never
// checked) counts as 1, the strictest.
func (p Policy) MergesPerHour() int {
	switch n := p.MaxPerHour; {
	case n == 0:
		return DefaultMaxPerHour
	case n < 1 || n > MaxMaxPerHour:
		return 1
	default:
		return n
	}
}

// StopAfter is merge.stop_after_break in force: StopUntilGreen when it
// isn't set, StopUntilPerson (the strictest) when it is a value Mergepace
// doesn't know.
func (p Policy) StopAfter() string {
	switch p.StopAfterBreak {
	case "":
		return StopUntilGreen
	case StopUntilPerson, StopUntilGreen, StopOff:
		return p.StopAfterBreak
	}
	return StopUntilPerson
}

// FreshBaseOn is merge.fresh_base in force: whether an allowed pull
// request waits for a fresh base before it merges (#3757). Anything but
// an explicit off counts as on, the default and the stricter.
func (p Policy) FreshBaseOn() bool {
	return p.FreshBase == nil || *p.FreshBase
}

// FreshBaseOff is merge.fresh_base set to off.
func FreshBaseOff() *bool {
	off := false
	return &off
}

// WithBrake is p with the brake (merge.max_per_hour,
// merge.stop_after_break, merge.fresh_base) as saved has it, unset when
// saved is nil: what a save that doesn't change the brake keeps (unset
// stays unset, so the level above's value is inherited).
func (p Policy) WithBrake(saved *Policy) Policy {
	p.MaxPerHour, p.StopAfterBreak, p.FreshBase = 0, "", nil
	if saved != nil {
		p.MaxPerHour, p.StopAfterBreak, p.FreshBase = saved.MaxPerHour, saved.StopAfterBreak, saved.FreshBase
	}
	return p
}

// KeepBrakeInForce is p, the brake as picked on a page, with each choice
// left as the one in force (inForce) put back as saved has it (WithBrake),
// so a value the page only showed stays as saved, unset included.
func (p Policy) KeepBrakeInForce(saved *Policy, inForce Policy) Policy {
	kept := Policy{}.WithBrake(saved)
	if p.MaxPerHour == inForce.MergesPerHour() {
		p.MaxPerHour = kept.MaxPerHour
	}
	if p.StopAfterBreak == inForce.StopAfter() {
		p.StopAfterBreak = kept.StopAfterBreak
	}
	if p.FreshBaseOn() == inForce.FreshBaseOn() {
		p.FreshBase = kept.FreshBase
	}
	return p
}

// stopRank orders stop_after_break choices, higher is stricter.
func stopRank(v string) int {
	switch v {
	case StopOff:
		return 0
	case StopUntilGreen:
		return 1
	}
	return 2
}

// StopTitle is a stop_after_break choice in words.
func StopTitle(v string) string {
	switch v {
	case StopOff:
		return "don't stop"
	case StopUntilGreen:
		return "stop until a person resumes it or main is green for 30 minutes"
	}
	return "stop until a person resumes it"
}

// BrakeChanges says what changes in the brake from saved to now, in the
// words of the "Start again" confirmation: a higher merges-per-hour cap or
// a weaker stop after a bad merge, or no wait for a fresh base, is looser.
func BrakeChanges(saved, now Policy) []Change {
	var out []Change
	if a, b := saved.MergesPerHour(), now.MergesPerHour(); a != b {
		kind, word := ChangeStricter, "Stricter"
		if b > a {
			kind, word = ChangeLooser, "Looser"
		}
		out = append(out, Change{kind, fmt.Sprintf("%s: Mergepace merges at most %d pull requests an hour (was %d).", word, b, a)})
	}
	if a, b := saved.StopAfter(), now.StopAfter(); a != b {
		kind, word := ChangeStricter, "Stricter"
		if stopRank(b) < stopRank(a) {
			kind, word = ChangeLooser, "Looser"
		}
		out = append(out, Change{kind, fmt.Sprintf("%s: after a merge breaks main: %s (was: %s).", word, StopTitle(b), StopTitle(a))})
	}
	if a, b := saved.FreshBaseOn(), now.FreshBaseOn(); a != b {
		if b {
			out = append(out, Change{ChangeStricter, "Stricter: Mergepace waits for a fresh base before merging: when the base branch has changed the same folders since a pull request's tests ran, it waits for tests on the updated branch."})
		} else {
			out = append(out, Change{ChangeLooser, "Looser: Mergepace no longer waits for a fresh base before merging: a pull request can merge on tests that didn't see the latest changes to the same folders."})
		}
	}
	return out
}

// validateBrake says what is wrong with p's brake settings.
func (p Policy) validateBrake() error {
	if p.MaxPerHour != 0 && (p.MaxPerHour < 1 || p.MaxPerHour > MaxMaxPerHour) {
		return fmt.Errorf("Merges per hour must be from 1 to %d.", MaxMaxPerHour)
	}
	if !oneOf(p.StopAfterBreak, "", StopUntilPerson, StopUntilGreen, StopOff) {
		return fmt.Errorf("Stop after a bad merge must be one of %s, %s or %s.", StopUntilPerson, StopUntilGreen, StopOff)
	}
	return nil
}
