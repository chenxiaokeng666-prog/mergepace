package wording

import "time"

// ResetAt is until in UTC as "15:04 UTC", with the day ("2 Jan 15:04
// UTC") when it isn't now's day (in UTC): how a hold that ends by itself
// says when, in the notifications, the dispatcher's reasons and the stuck
// fixes, so they say it alike.
func ResetAt(until, now time.Time) string {
	u := until.UTC()
	if y, m, d := now.UTC().Date(); u.Year() == y && u.Month() == m && u.Day() == d {
		return u.Format("15:04 UTC")
	}
	return u.Format("2 Jan 15:04 UTC")
}
