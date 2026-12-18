package usage

import (
	"testing"
	"time"
)

func TestForecast(t *testing.T) {
	t.Parallel()
	// Saturday 2026-11-14 12:30 UTC.
	now := time.Date(2026, 11, 14, 12, 30, 0, 0, time.UTC)
	weekly := Window{Kind: WindowFixed, Weekly: true, Weekday: time.Monday, Hour: 9}
	hours := func(per int64, n int) []HourUsage {
		var u []HourUsage
		for i := 1; i <= n; i++ {
			u = append(u, HourUsage{Hour: now.Truncate(time.Hour).Add(-time.Duration(i) * time.Hour), Tokens: per})
		}
		return u
	}
	withPartial := func(u []HourUsage, partial int64) []HourUsage {
		return append(u, HourUsage{Hour: now.Truncate(time.Hour), Tokens: partial})
	}
	tests := []struct {
		name     string
		b        Budget
		use      []HourUsage
		reserved int64
		want     string // sentence; "" when it doesn't run out
	}{
		{name: "no samples", b: Budget{Amount: 100, Window: weekly}},
		{name: "weekly runs out", b: Budget{Amount: 1_000_000, Window: weekly}, use: hours(20_000, 24),
			want: "At this pace this week's budget runs out Sun 14:30 (it resets Mon 09:00)."},
		{name: "weekly holds", b: Budget{Amount: 10_000_000, Window: weekly}, use: hours(1_000, 24)},
		{name: "reserved tips it over", b: Budget{Amount: 1_000_000, Window: weekly}, use: hours(1_000, 24), reserved: 975_000,
			want: "At this pace this week's budget runs out Sat 13:30 (it resets Mon 09:00)."},
		{name: "daily fixed", b: Budget{Amount: 230_000, Window: Window{Kind: WindowFixed, Hour: 18}}, use: hours(10_000, 24),
			want: "At this pace today's budget runs out Sat 17:30 (it resets Sat 18:00)."},
		{name: "rolling 5h uses the last hour only", b: Budget{Amount: 100_000, Window: Window{Kind: WindowRolling, Hours: 5}},
			use:  []HourUsage{{Hour: now.Truncate(time.Hour).Add(-time.Hour), Tokens: 40_000}, {Hour: now.Truncate(time.Hour).Add(-3 * time.Hour), Tokens: 20_000}},
			want: "At this pace this 5-hour budget runs out Sat 13:30 (it resets Sat 17:30)."},
		{name: "rolling 5h steady pace with a partial hour holds", b: Budget{Amount: 1_000_000, Window: Window{Kind: WindowRolling, Hours: 5}},
			use: withPartial(hours(100_000, 5), 50_000)},
		{name: "daily steady pace with a partial hour holds", b: Budget{Amount: 240_000, Window: Window{Kind: WindowFixed, Hour: 18}},
			use: withPartial(hours(10_000, 24), 5_000)},
		{name: "huge amount and tiny pace holds", b: Budget{Amount: 100_000_000_000, Window: weekly}, use: hours(1, 24)},
		{name: "already over", b: Budget{Amount: 1_000, Window: Window{Kind: WindowRolling, Hours: 24}}, use: hours(1_000, 3),
			want: "At this pace this 24-hour budget runs out Sat 12:30 (it resets Sun 12:30)."},
		{name: "no amount", b: Budget{Window: weekly}, use: hours(5, 5)},
	}
	for _, tc := range tests {
		got := Forecast(tc.b, tc.use, tc.reserved, now)
		if got.Sentence != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got.Sentence, tc.want)
		}
		if got.Runs() != (tc.want != "") {
			t.Errorf("%s: Runs() = %v", tc.name, got.Runs())
		}
	}
}

func TestWindowReset(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC) // Monday exactly at the reset
	w := Window{Kind: WindowFixed, Weekly: true, Weekday: time.Monday, Hour: 9}
	if got, want := w.Reset(now), now.AddDate(0, 0, 7); !got.Equal(want) {
		t.Errorf("at the reset: %v, want %v", got, want)
	}
	if got, want := (Window{Kind: WindowFixed, Hour: 8}).Reset(now), now.Add(23*time.Hour); !got.Equal(want) {
		t.Errorf("daily: %v, want %v", got, want)
	}
}
