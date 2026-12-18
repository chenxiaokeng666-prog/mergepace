package wording

import (
	"testing"
	"time"
)

func TestResetAt(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 6, 23, 30, 0, 0, time.FixedZone("EST", -5*3600)) // 04:30 UTC on the 7th
	for _, c := range []struct {
		d    time.Duration
		want string
	}{
		{-time.Hour, "03:30 UTC"},
		{0, "04:30 UTC"},
		{6 * time.Hour, "10:30 UTC"},
		{30 * time.Hour, "8 Nov 10:30 UTC"},
		{-5 * time.Hour, "6 Nov 23:30 UTC"},
	} {
		if got := ResetAt(now.Add(c.d), now); got != c.want {
			t.Errorf("ResetAt(now%+v) = %q, want %q", c.d, got, c.want)
		}
	}
}
