package pace

import (
	"testing"
	"time"
)

func TestMedianWait(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	ago := func(m int) time.Time { return now.Add(-time.Duration(m) * time.Minute) }
	cases := []struct {
		name string
		jobs []JobWait
		want time.Duration
		ok   bool
	}{
		{"no jobs is unknown", nil, 0, false},
		{"only old jobs is unknown", []JobWait{{Created: ago(40), Started: ago(39)}}, 0, false},
		{"odd count takes the middle", []JobWait{
			{Created: ago(20), Started: ago(19)}, {Created: ago(20), Started: ago(10)}, {Created: ago(20), Started: ago(2)}}, 10 * time.Minute, true},
		{"even count averages the middle two", []JobWait{
			{Created: ago(20), Started: ago(18)}, {Created: ago(20), Started: ago(14)}}, 4 * time.Minute, true},
		{"a job still queued counts at its age", []JobWait{
			{Created: ago(25)}, {Created: ago(25)}, {Created: ago(5), Started: ago(5)}}, 25 * time.Minute, true},
		{"a start before the queue time counts as no wait", []JobWait{{Created: ago(5), Started: ago(6)}}, 0, true},
	}
	for _, c := range cases {
		got, ok := MedianWait(c.jobs, now)
		if got != c.want || ok != c.ok {
			t.Errorf("%s: got %v, %v; want %v, %v", c.name, got, ok, c.want, c.ok)
		}
	}
}
