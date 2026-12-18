package web

import (
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/stuck"
)

// #6458 gap 4: with no agent working, pull requests stuck for an hour or
// more are said on the board, whatever the pace reason says.
func TestStallLine(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 12, 23, 0, 0, 0, time.UTC)
	items := []stuck.Item{
		{Kind: "checks_missing", Ref: "PR #2014", Since: now.Add(-6 * time.Hour)},
		{Kind: "ci_failing", Ref: "PR #1981", Since: now.Add(-2 * time.Hour)},
		{Kind: "ci_failing", Ref: "PR #1981", Since: now.Add(-2 * time.Hour)}, // one pull request, two items
		{Kind: "changes_not_fixed", Ref: "PR #2012", Since: now.Add(-10 * time.Minute)},
		{Kind: "main_red", Ref: "main", Since: now.Add(-9 * time.Hour)},
	}
	if got, want := stallLine(0, items, now), "No agent is working while 2 pull requests are stuck, the oldest for 6 hours. Stuck lists what each needs."; got != want {
		t.Fatalf("stallLine = %q, want %q", got, want)
	}
	if got := stallLine(1, items, now); got != "" {
		t.Fatalf("stallLine with an agent working = %q, want none", got)
	}
	if got := stallLine(0, items[3:], now); got != "" {
		t.Fatalf("stallLine with nothing stuck an hour = %q, want none", got)
	}
}
