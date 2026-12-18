package store

import (
	"context"
	"testing"
	"time"
)

// #3138: each copy's counts are upserted as absolute numbers, so a
// repeated write doesn't count twice; the hour's sums add every copy up
// (one that stopped included), leaving out the asking copy; the window
// count takes each copy's latest over the hours; rows past 48 hours go.
func TestGitHubCallsSaveAndSum(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	hour := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	reset := hour.Add(40 * time.Minute)
	now := hour.Add(30 * time.Minute)
	save := func(copy string, at time.Time, g ...GitHubCalls) {
		t.Helper()
		if err := db.SaveGitHubCalls(ctx, copy, g, at); err != nil {
			t.Fatal(err)
		}
	}
	sum := func(except string, h, w time.Time) GitHubCalls {
		t.Helper()
		g, err := db.GitHubCallsHour(ctx, "acme", h, w, except)
		if err != nil {
			t.Fatal(err)
		}
		return g
	}

	a := GitHubCalls{Installation: "acme", Hour: hour, Calls: map[string]int{"merge check": 10, "page": 4}, FromCache: 3, WindowReset: reset, WindowCalls: 12}
	save("a", now, a)
	save("a", now, a) // a retry: replaces, never adds
	a.Calls["merge check"] = 11
	a.WindowCalls = 13
	save("a", now.Add(time.Minute), a)
	save("b", now, GitHubCalls{Installation: "acme", Hour: hour, Calls: map[string]int{"merge check": 5, "dispatcher": 2}, FromCache: 1, WindowReset: reset, WindowCalls: 7})
	// Another installation and another hour don't count.
	save("b", now, GitHubCalls{Installation: "other", Hour: hour, Calls: map[string]int{"page": 99}, FromCache: 9})
	save("b", now, GitHubCalls{Installation: "acme", Hour: hour.Add(-time.Hour), Calls: map[string]int{"page": 50}, WindowReset: reset, WindowCalls: 3})

	g := sum("", hour, reset)
	if g.Calls["merge check"] != 16 || g.Calls["page"] != 4 || g.Calls["dispatcher"] != 2 || len(g.Calls) != 3 {
		t.Fatalf("calls %v; want merge check 16, page 4, dispatcher 2", g.Calls)
	}
	if g.FromCache != 4 {
		t.Fatalf("from cache %d; want 4", g.FromCache)
	}
	if g.WindowCalls != 20 { // a's 13, b's largest 7 (its older hour's 3 is the same window)
		t.Fatalf("window calls %d; want 20", g.WindowCalls)
	}
	// Leaving out the asking copy.
	if g := sum("a", hour, reset); g.Calls["merge check"] != 5 || g.Calls["page"] != 0 || g.FromCache != 1 || g.WindowCalls != 7 {
		t.Fatalf("without a: %+v", g)
	}
	// No window known: no window count.
	if g := sum("", hour, time.Time{}); g.WindowCalls != 0 {
		t.Fatalf("window calls %d with no window", g.WindowCalls)
	}

	// Rows older than 48 hours are deleted by the next save.
	old := hour.Add(-49 * time.Hour)
	save("c", old.Add(time.Minute), GitHubCalls{Installation: "acme", Hour: old, Calls: map[string]int{"page": 1}})
	if g := sum("", old, time.Time{}); g.Calls["page"] != 1 {
		t.Fatalf("an old row wasn't saved: %v", g.Calls)
	}
	save("a", now, a)
	if g := sum("", old, time.Time{}); len(g.Calls) != 0 {
		t.Fatalf("a row older than 48 hours is kept: %v", g.Calls)
	}
	var n int
	if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM github_calls WHERE hour = $1`, hour).Scan(&n); err != nil {
		t.Fatal(err)
	}
	// a: its own row + 2 callers; b: its own row + 2 callers (acme), +1 +1 (other).
	if n != 8 {
		t.Fatalf("%d rows for the hour; want 8 (one per copy, installation and caller)", n)
	}
}

// #3253: answers from the cache are saved per caller, and the copy's own row
// keeps the rest, so the installation's total is the same as before.
func TestGitHubCallsCachedByCaller(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	hour := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	g := GitHubCalls{Installation: "acme", Hour: hour, Calls: map[string]int{"merge check": 3, "page": 1},
		FromCache: 4, CachedBy: map[string]int{"merge check": 2, "": 1}}
	if err := db.SaveGitHubCalls(ctx, "a", []GitHubCalls{g}, hour); err != nil {
		t.Fatal(err)
	}
	got, err := db.GitHubCallsHour(ctx, "acme", hour, time.Time{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if got.FromCache != 4 || got.CachedBy["merge check"] != 2 || got.CachedBy["other"] != 1 || got.CachedBy["page"] != 0 {
		t.Fatalf("from cache %d by caller %v; want 4, merge check 2, other 1", got.FromCache, got.CachedBy)
	}
	if got.Calls["merge check"] != 3 || got.Calls["page"] != 1 {
		t.Fatalf("calls %v", got.Calls)
	}
	var own int
	if err := db.pool.QueryRow(ctx, `SELECT from_cache FROM github_calls WHERE copy = 'a' AND caller = ''`).Scan(&own); err != nil {
		t.Fatal(err)
	}
	if own != 1 { // 4 in all, 3 named
		t.Fatalf("the copy's own row holds %d; want the remainder, 1", own)
	}
}
