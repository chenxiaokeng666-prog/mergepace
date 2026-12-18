package store

import (
	"context"
	"time"
)

// GitHub calls by caller across server copies and restarts (#3138).
//
// Each server copy keeps its hour's calls in memory and writes them here
// about once a minute, at the hour's turn and when it stops, as absolute
// numbers under its own copy ID (a new one at each start), so a retry or a
// second write never counts twice and a copy that stopped keeps its counts.
// The hour's sums add every copy's rows up. Nothing here names a
// repository or a person: the installation's account, a caller name and
// numbers.

// KeepGitHubCalls is how long the counts are kept.
const KeepGitHubCalls = 48 * time.Hour

// githubCallsBatch is the most rows one statement writes.
const githubCallsBatch = 1000

// githubCallsCleanMax bounds the old rows one save deletes.
const githubCallsCleanMax = 5000

// GitHubCalls is one copy's counts for one installation and UTC hour.
type GitHubCalls struct {
	// Installation is the installation's account ("token" for a plain
	// token, "app-jwt" for the App's own calls).
	Installation string
	// Hour is the UTC hour counted (on the hour).
	Hour time.Time
	// Calls is the calls made, by caller.
	Calls map[string]int
	// FromCache is the answers served from the cache (304s, which GitHub
	// doesn't count).
	FromCache int
	// CachedBy is FromCache by caller (each caller's calls include them).
	// Saved in each caller's row; the copy's own row ("") keeps the rest.
	CachedBy map[string]int
	// WindowReset is when GitHub's current rate-limit window resets (zero
	// when not known), and WindowCalls this copy's calls GitHub counts in
	// it.
	WindowReset time.Time
	WindowCalls int
}

// SaveGitHubCalls writes copy's counts at now, replacing what copy wrote
// before for the same installation, hour and caller, and deletes rows
// older than KeepGitHubCalls (at most githubCallsCleanMax a save).
func (db *DB) SaveGitHubCalls(ctx context.Context, copy string, counts []GitHubCalls, now time.Time) error {
	var inst, callers []string
	var hours, resets []*time.Time
	var calls, cached, window []int
	flush := func() error {
		if len(inst) == 0 {
			return nil
		}
		_, err := db.pool.Exec(ctx, `INSERT INTO github_calls
			(installation, hour, copy, caller, calls, from_cache, window_reset, window_calls, saved)
			SELECT i, h, $1, c, n, f, r, w, $2
			FROM unnest($3::text[], $4::timestamptz[], $5::text[], $6::int[], $7::int[], $8::timestamptz[], $9::int[]) AS u(i, h, c, n, f, r, w)
			ON CONFLICT (installation, hour, copy, caller) DO UPDATE SET
				calls = EXCLUDED.calls, from_cache = EXCLUDED.from_cache,
				window_reset = EXCLUDED.window_reset, window_calls = EXCLUDED.window_calls, saved = EXCLUDED.saved`,
			copy, now, inst, hours, callers, calls, cached, resets, window)
		inst, hours, callers, calls, cached, resets, window = inst[:0], hours[:0], callers[:0], calls[:0], cached[:0], resets[:0], window[:0]
		return err
	}
	add := func(g GitHubCalls, caller string, n, f, w int, r *time.Time) error {
		h := g.Hour.UTC()
		inst, hours, callers = append(inst, g.Installation), append(hours, &h), append(callers, caller)
		calls, cached, resets, window = append(calls, n), append(cached, f), append(resets, r), append(window, w)
		if len(inst) >= githubCallsBatch {
			return flush()
		}
		return nil
	}
	for _, g := range counts {
		var r *time.Time
		if !g.WindowReset.IsZero() {
			t := g.WindowReset.UTC()
			r = &t
		}
		// Each caller's row: its calls and the answers from the cache.
		calls, cached := map[string]int{}, map[string]int{}
		for caller, n := range g.Calls {
			calls[rowCaller(caller)] += n
		}
		inCallers := 0
		for caller, n := range g.CachedBy {
			if n > 0 {
				cached[rowCaller(caller)] += n
				inCallers += n
			}
		}
		// The copy's own row: the answers from the cache no caller is named
		// for (so the sums don't count any twice) and GitHub's window.
		if err := add(g, "", 0, max(0, g.FromCache-inCallers), g.WindowCalls, r); err != nil {
			return err
		}
		for caller, n := range calls {
			if err := add(g, caller, n, cached[caller], 0, nil); err != nil {
				return err
			}
		}
		for caller, f := range cached {
			if _, ok := calls[caller]; !ok {
				if err := add(g, caller, 0, f, 0, nil); err != nil {
					return err
				}
			}
		}
	}
	if err := flush(); err != nil {
		return err
	}
	_, err := db.pool.Exec(ctx, `DELETE FROM github_calls WHERE ctid IN
		(SELECT ctid FROM github_calls WHERE hour < $1 LIMIT $2)`, now.Add(-KeepGitHubCalls), githubCallsCleanMax)
	return err
}

// rowCaller is the caller name a row is saved under.
func rowCaller(caller string) string {
	if caller == "" {
		return "other"
	}
	return caller
}

// GitHubCallsHour sums installation's counts for the UTC hour across every
// copy but except (the caller's own copy, which adds its live numbers;
// "" for none): the calls by caller, the answers from the cache, and the
// calls in GitHub's window that resets at windowReset (each copy's
// latest, over every hour; 0 when windowReset is zero).
func (db *DB) GitHubCallsHour(ctx context.Context, installation string, hour, windowReset time.Time, except string) (GitHubCalls, error) {
	out := GitHubCalls{Installation: installation, Hour: hour.UTC(), Calls: map[string]int{}, CachedBy: map[string]int{}, WindowReset: windowReset}
	rows, err := db.pool.Query(ctx, `SELECT caller, sum(calls)::bigint, sum(from_cache)::bigint FROM github_calls
		WHERE installation = $1 AND hour = $2 AND copy <> $3 GROUP BY caller`, installation, hour.UTC(), except)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var caller string
		var n, f int64
		if err := rows.Scan(&caller, &n, &f); err != nil {
			rows.Close()
			return out, err
		}
		out.FromCache += int(f)
		if caller != "" && f > 0 {
			out.CachedBy[caller] += int(f)
		}
		if caller != "" && n > 0 {
			out.Calls[caller] += int(n)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, err
	}
	if !windowReset.IsZero() {
		// A copy's window count only grows within a window, and its rows of
		// two hours may hold the same window: its largest is its count.
		var w int64
		if err := db.pool.QueryRow(ctx, `SELECT coalesce(sum(m), 0)::bigint FROM
			(SELECT max(window_calls) AS m FROM github_calls
			 WHERE installation = $1 AND caller = '' AND window_reset = $2 AND copy <> $3 GROUP BY copy) s`,
			installation, windowReset.UTC(), except).Scan(&w); err != nil {
			return out, err
		}
		out.WindowCalls = int(w)
	}
	return out, nil
}
