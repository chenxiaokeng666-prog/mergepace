package setupcheck

import (
	"testing"
	"time"
)

// #3762: when the counted runs begin at the first report, the row says
// "since <date>" instead of "in the last 7 days", and is done when those
// runs reported.
func TestUsageRowSinceFirstReport(t *testing.T) {
	t.Parallel()
	since := time.Date(2026, time.November, 20, 14, 21, 0, 0, time.UTC)
	cases := []struct {
		name    string
		u       UsageFacts
		state   State
		problem string
		detail  string
	}{
		{"done", usageRuns(12, 12, 0, false), Done, "",
			"Installed: 12 of 12 runs since 20 Nov reported how much they used. Last run reported: yes (4 minutes ago)."},
		{"done with a budget", usageRuns(12, 12, 12, true), Done, "",
			"Installed: 12 of 12 runs since 20 Nov reported how much they used, and sent it before each Mergepace call. Last run reported: yes (4 minutes ago)."},
		{"runs since that didn't report", usageRuns(10, 8, 0, false), Problem, "usage_missing",
			"Mergepace doesn't know how much 2 of 10 runs since 20 Nov used. Last run reported: yes (4 minutes ago). Run an agent again, or check the usage report is set up for each agent."},
		{"no snapshots", usageRuns(10, 10, 0, true), Problem, "usage_no_snapshots",
			"A usage budget is set, but 10 of 10 runs since 20 Nov didn't report how much they used before each Mergepace call, so Mergepace can't stop them at the budget. Last run reported: yes (4 minutes ago). Check the usage report is set up for each agent."},
	}
	for _, c := range cases {
		c.u.Hook, c.u.Since = true, since
		r := UsageRow(c.u)
		if r.State != c.state || r.Problem != c.problem || r.Detail != c.detail {
			t.Errorf("%s: got %s %q %q\nwant %s %q %q", c.name, r.State, r.Problem, r.Detail, c.state, c.problem, c.detail)
		}
	}
	// Without a start of its own the row keeps counting the last 7 days.
	u := usageRuns(12, 12, 0, false)
	u.Hook = true
	if r := UsageRow(u); r.Detail != "12 of 12 runs in the last 7 days reported how much they used. Last run reported: yes (4 minutes ago)." {
		t.Errorf("no Since: %q", r.Detail)
	}
}
