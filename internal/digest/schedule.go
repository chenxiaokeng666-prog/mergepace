package digest

import (
	"errors"
	"fmt"
	"hash/fnv"
	"slices"
	"strings"
	"time"
	_ "time/tzdata" // the time zones, wherever the server runs
)

// DefaultAt is the send time when none is picked: 20:30 in the
// repository's time zone.
const DefaultAt = "20:30"

// DefaultZone is the time zone when none is picked (through the API);
// the Settings page preselects the admin's browser's zone.
const DefaultZone = "UTC"

// Spread is the longest a repository's send is put off after its time,
// by a fixed amount per repository, so repositories with the same time
// don't all send at once.
const Spread = 10 * time.Minute

// LateLimit is how late a send may still go out, after its time and
// spread (the server was down, or the database couldn't be reached); a
// later one is skipped, and the next day's covers the time since.
const LateLimit = 6 * time.Hour

// Times are the send times a person picks from: every half hour.
var Times = func() []string {
	var out []string
	for h := range 24 {
		out = append(out, fmt.Sprintf("%02d:00", h), fmt.Sprintf("%02d:30", h))
	}
	return out
}()

// Zones are the time zones a person picks from (IANA names). The page
// preselects the browser's zone when it is one of them.
var Zones = []string{
	"UTC",
	"Africa/Abidjan", "Africa/Cairo", "Africa/Casablanca", "Africa/Johannesburg", "Africa/Lagos", "Africa/Nairobi",
	"America/Anchorage", "America/Argentina/Buenos_Aires", "America/Bogota", "America/Caracas", "America/Chicago",
	"America/Denver", "America/Edmonton", "America/Halifax", "America/Lima", "America/Los_Angeles", "America/Mexico_City",
	"America/Montevideo", "America/New_York", "America/Phoenix", "America/Regina", "America/Santiago", "America/Sao_Paulo",
	"America/St_Johns", "America/Toronto", "America/Vancouver", "America/Winnipeg",
	"Asia/Bangkok", "Asia/Dhaka", "Asia/Dubai", "Asia/Ho_Chi_Minh", "Asia/Hong_Kong", "Asia/Jakarta", "Asia/Jerusalem",
	"Asia/Karachi", "Asia/Kathmandu", "Asia/Kolkata", "Asia/Manila", "Asia/Riyadh", "Asia/Seoul", "Asia/Shanghai",
	"Asia/Singapore", "Asia/Taipei", "Asia/Tehran", "Asia/Tokyo",
	"Atlantic/Azores", "Atlantic/Reykjavik",
	"Australia/Adelaide", "Australia/Brisbane", "Australia/Darwin", "Australia/Perth", "Australia/Sydney",
	"Europe/Amsterdam", "Europe/Athens", "Europe/Berlin", "Europe/Brussels", "Europe/Bucharest", "Europe/Dublin",
	"Europe/Helsinki", "Europe/Istanbul", "Europe/Kyiv", "Europe/Lisbon", "Europe/London", "Europe/Madrid",
	"Europe/Moscow", "Europe/Paris", "Europe/Prague", "Europe/Rome", "Europe/Stockholm", "Europe/Warsaw", "Europe/Zurich",
	"Pacific/Auckland", "Pacific/Honolulu",
}

// Schedule is when a repository's digest is sent: a time of day (HH:MM)
// in a time zone, kept by name so 20:30 stays 20:30 across daylight
// saving.
type Schedule struct {
	At   string
	Zone string
	loc  *time.Location
	h, m int
}

// ParseSchedule reads a send time and a time zone, as saved; empty values
// are the defaults. The error says what to fix.
func ParseSchedule(at, zone string) (Schedule, error) {
	at, zone = strings.TrimSpace(at), strings.TrimSpace(zone)
	if at == "" {
		at = DefaultAt
	}
	if zone == "" {
		zone = DefaultZone
	}
	if !slices.Contains(Times, at) {
		return Schedule{}, errors.New("pick a send time from the list, such as 20:30")
	}
	if !slices.Contains(Zones, zone) {
		return Schedule{}, errors.New("pick a time zone from the list, such as Europe/London")
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return Schedule{}, errors.New("pick a time zone from the list, such as Europe/London")
	}
	var h, m int
	if _, err := fmt.Sscanf(at, "%02d:%02d", &h, &m); err != nil {
		return Schedule{}, errors.New("pick a send time from the list, such as 20:30")
	}
	return Schedule{At: at, Zone: zone, loc: loc, h: h, m: m}, nil
}

// on is the send time on the local day that holds t.
func (s Schedule) on(t time.Time) time.Time {
	loc := s.loc
	if loc == nil {
		loc = time.UTC
	}
	l := t.In(loc)
	return time.Date(l.Year(), l.Month(), l.Day(), s.h, s.m, 0, 0, loc)
}

// Last is the latest send time at or before now, and the one before it:
// the time a digest sent at last covers. Both are on whole local days, so
// a day with a daylight-saving change is 23 or 25 hours long.
func (s Schedule) Last(now time.Time) (last, before time.Time) {
	last = s.on(now)
	if last.After(now) {
		last = s.dayBefore(last)
	}
	return last, s.dayBefore(last)
}

// dayBefore is the send time on the local day before t's.
func (s Schedule) dayBefore(t time.Time) time.Time {
	loc := s.loc
	if loc == nil {
		loc = time.UTC
	}
	l := t.In(loc)
	return time.Date(l.Year(), l.Month(), l.Day()-1, s.h, s.m, 0, 0, loc)
}

// Day is the local date of a send time, as the key that sends it once:
// "2026-11-17".
func (s Schedule) Day(t time.Time) string {
	loc := s.loc
	if loc == nil {
		loc = time.UTC
	}
	return t.In(loc).Format(time.DateOnly)
}

// Offset is repo's fixed share of Spread: the same for a repository every
// day and on every server copy.
func Offset(repo string) time.Duration {
	h := fnv.New32a()
	_, _ = h.Write([]byte(strings.ToLower(repo)))
	return time.Duration(h.Sum32()%uint32(Spread/time.Second)) * time.Second
}

// Due says whether repo's digest is due at now under s: due is the send
// time it is for (its day is the key that sends it once), since the time
// it covers from. ok is false before the send time plus repo's Offset,
// and after LateLimit past it.
func (s Schedule) Due(repo string, now time.Time) (due, since time.Time, ok bool) {
	last, before := s.Last(now.Add(-Offset(repo)))
	at := last.Add(Offset(repo))
	if now.Before(at) || now.Sub(at) > LateLimit {
		return last, before, false
	}
	return last, before, true
}

// Weekly says whether the digest for the send time t is the week's: the
// one on a Monday in the schedule's time zone, which carries "This week".
func (s Schedule) Weekly(t time.Time) bool {
	loc := s.loc
	if loc == nil {
		loc = time.UTC
	}
	return t.In(loc).Weekday() == time.Monday
}
