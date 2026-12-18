package store

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/usage"
)

// BucketScope is one budget level whose buckets RebuildBudgetBucketsTx
// rebuilds, and the repositories under it.
type BucketScope struct {
	Level BudgetLevel
	// Repos are the repositories under the level (any case): for a
	// repository's level kept by its key, the repository's name now (its
	// runs started under an earlier name are found by its key); ignored
	// for a repository's level kept by its name (its key) and the
	// server's (every repository).
	Repos []string
}

// Limits on a rebuild.
const (
	maxRebuildRepos   = 10000
	maxRebuildReports = 1000000
)

// RebuildBudgetBucketsTx rebuilds the usage buckets of each scope's level
// in tx, from its repositories' reports that count and assumed rows of the
// last window (the level's longest budget window, at most
// KeepUsageBuckets), as counting them one by one would have: when a
// level's first budget is set (in the setting's transaction) and, for the
// old and the new project, when a repository moves between projects (after
// project_repos changed in tx). It takes the levels' locks, in order, the
// same as counting a report. counts gives how each repository's reports
// count (its Weights, RunLimits and TwiceReserved; its Levels are not
// read); an error from it stops the rebuild. A level's older buckets are
// deleted: they were counted for other repositories.
func RebuildBudgetBucketsTx(ctx context.Context, tx pgx.Tx, scopes []BucketScope, counts func(repo string) (*BudgetCount, error), window time.Duration, now time.Time) error {
	if counts == nil || now.IsZero() {
		return errors.New("RebuildBudgetBucketsTx needs how reports count and the time")
	}
	now = now.UTC()
	window = min(max(window, usage.BucketSize), KeepUsageBuckets)
	from := usage.BucketStart(now.Add(-window))
	levels := make([]BudgetLevel, 0, len(scopes))
	for _, s := range scopes {
		if s.Level.Kind == BudgetRepo && strings.TrimSpace(s.Level.Key) == "" {
			return errors.New("a repository's level needs its key, or its owner/name when its ID isn't known")
		}
		if s.Level.Kind == BudgetRepo && isRepoKey(s.Level.Key) && len(s.Repos) == 0 {
			return errors.New("a repository's level kept by its key needs the repository's name too")
		}
		if len(s.Repos) > maxRebuildRepos {
			return fmt.Errorf("a level with more than %d repositories can't be rebuilt at once", maxRebuildRepos)
		}
		levels = append(levels, normLevel(s.Level.Key, s.Level))
	}
	if _, err := lockLevels(ctx, tx, levels); err != nil {
		return err
	}
	cache := map[string]*BudgetCount{}
	countFor := func(repo string) (*BudgetCount, error) {
		k := strings.ToLower(repo)
		if c, ok := cache[k]; ok {
			return c, nil
		}
		c, err := counts(repo)
		if err != nil {
			return nil, err
		}
		if c == nil {
			return nil, fmt.Errorf("how %s's reports count in budgets isn't known", repo)
		}
		cache[k] = c
		return c, nil
	}
	for _, s := range scopes {
		if err := rebuildLevel(ctx, tx, s, countFor, from, now); err != nil {
			return err
		}
	}
	return nil
}

// bucketKey is one bucket row of a level.
type bucketKey struct {
	tier string
	at   time.Time
}

// rebuildLevel rebuilds one level's buckets (RebuildBudgetBucketsTx); its
// lock is taken.
func rebuildLevel(ctx context.Context, tx pgx.Tx, s BucketScope, countFor func(string) (*BudgetCount, error), from, now time.Time) error {
	l := normLevel(s.Level.Key, s.Level)
	shared := l.shared()
	scope := `true`
	args := []any{from, from.Add(-KeepUsageBuckets)}
	// names: the repository's level's names (lower case), whose rows
	// kept under a name go too.
	var names []string
	key := ""
	switch l.Kind {
	case BudgetServer:
	case BudgetRepo:
		if isRepoKey(l.Key) {
			key = l.Key
			for _, r := range s.Repos {
				names = append(names, strings.ToLower(strings.TrimSpace(r)))
			}
		} else {
			names = []string{strings.ToLower(l.Key)}
		}
		// Its name now, and runs started under an earlier one by its key.
		scope = `(lower(%[1]s.repo) = ANY($3) OR ($4 <> '' AND %[1]s.start_id <> '' AND EXISTS (SELECT 1 FROM usage_reservations v
			WHERE lower(v.repo) = lower(%[1]s.repo) AND v.start_id = %[1]s.start_id AND v.repo_key = $4)))`
		args = append(args, names, key)
	default:
		lower := make([]string, len(s.Repos))
		for i, r := range s.Repos {
			lower[i] = strings.ToLower(strings.TrimSpace(r))
		}
		scope = `lower(%[1]s.repo) = ANY($3)`
		args = append(args, lower)
	}
	in := func(alias string) string {
		if l.Kind == BudgetServer {
			return scope
		}
		return fmt.Sprintf(scope, alias)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM usage_buckets WHERE level_kind = $1 AND (lower(level_key) = lower($2) OR lower(level_key) = ANY($3))`,
		l.Kind, l.Key, names); err != nil {
		return err
	}
	type sums struct{ reported, assumed float64 }
	out := map[bucketKey]*sums{}
	add := func(tier string, at time.Time, n float64, assumed bool) {
		if n == 0 || math.IsNaN(n) || at.Before(from) {
			return
		}
		k := bucketKey{tier, usage.BucketStart(at)}
		if out[k] == nil {
			out[k] = &sums{}
		}
		if assumed {
			out[k].assumed += n
		} else {
			out[k].reported += n
		}
	}

	// A repository's level holds one repository's runs, under whichever
	// name each was started: grouped by the run alone.
	groupRepo := `lower(r.repo)`
	if l.Kind == BudgetRepo {
		groupRepo = `r.start_id`
	}
	sameRepo := func(a, b string) bool { return l.Kind == BudgetRepo || strings.EqualFold(a, b) }
	// Reports: those of the window, and the earlier ones of the same runs
	// (what a run counted before a report decides what it adds). A shared
	// level counts only runs with a start ID.
	where := `r.ignored_at IS NULL AND ` + in("r") + ` AND r.received_at >= $2 AND (r.received_at >= $1 OR EXISTS (
		SELECT 1 FROM usage_reports n WHERE n.received_at >= $1 AND n.ignored_at IS NULL AND lower(n.repo) = lower(r.repo)
		AND ((r.start_id <> '' AND n.start_id = r.start_id) OR (r.start_id = '' AND r.run IS NOT NULL AND n.start_id = '' AND n.run = r.run))))`
	if shared {
		where += ` AND r.start_id <> ''`
	}
	rows, err := tx.Query(ctx, `SELECT r.id, r.repo, r.start_id, coalesce(r.run, ''::bytea), r.received_at, r.source,
			r.tokens_read, r.tokens_written, r.tokens_cache_read, r.tokens_cache_write, r.tokens_reasoning
		FROM usage_reports r WHERE `+where+`
		ORDER BY `+groupRepo+`, r.start_id, r.run, r.received_at, r.id LIMIT `+fmt.Sprint(maxRebuildReports+1), args...)
	if err != nil {
		return err
	}
	type rebuildReport struct {
		id          int64
		repo, start string
		run         []byte
		at          time.Time
		rep         usage.Report
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (rebuildReport, error) {
		var r rebuildReport
		t := &r.rep.Tokens
		err := row.Scan(&r.id, &r.repo, &r.start, &r.run, &r.at, &r.rep.Source, &t.Read, &t.Written, &t.CacheRead, &t.CacheWrite, &t.Reasoning)
		r.at = r.at.UTC()
		return r, err
	})
	if err != nil {
		return err
	}
	if len(list) > maxRebuildReports {
		return fmt.Errorf("more than %d usage reports to rebuild a level's buckets from", maxRebuildReports)
	}
	// One run at a time: reports of one start ID, or of one run ID of an
	// agent that polls; a report with neither is a run of its own.
	for i := 0; i < len(list); {
		j := i + 1
		first := list[i]
		alone := first.start == "" && len(first.run) == 0
		for !alone && j < len(list) && sameRepo(list[j].repo, first.repo) && list[j].start == first.start &&
			string(list[j].run) == string(first.run) && (first.start != "" || len(list[j].run) > 0) {
			j++
		}
		group := list[i:j]
		i = j
		c, err := countFor(first.repo)
		if err != nil {
			return err
		}
		run := usageRun{repo: first.repo, start: first.start, hash: first.run, key: key}
		if err := run.describe(ctx, tx); err != nil {
			return err
		}
		cap, err := run.cap(ctx, tx, c)
		if err != nil {
			return err
		}
		totals := make([]float64, len(group))
		for k, r := range group {
			totals[k] = usage.Usage(r.rep, c.weights(r.rep.Source))
		}
		for k, r := range group {
			// What the run counted before this report: an agent that polls
			// only from the reports of the KeepUsageBuckets before it, as
			// counting it read them.
			var before float64
			for m := 0; m < k; m++ {
				if run.start == "" && group[m].at.Before(r.at.Add(-KeepUsageBuckets)) {
					continue
				}
				before = math.Max(before, totals[m])
			}
			own, sh := usage.Added(before, math.Max(totals[k], 0), cap)
			n := own
			if shared {
				n = sh
			}
			add(run.tier, r.at, n, false)
		}
	}

	// Assumed rows of the window, each as it was added: on top of what its
	// run reported.
	rows, err = tx.Query(ctx, `SELECT a.repo, a.start_id, a.amount, a.written_at FROM usage_assumed a
		WHERE a.written_at >= $1 AND a.written_at >= $2 AND a.start_id <> '' AND `+in("a")+`
		ORDER BY lower(a.repo), a.start_id LIMIT `+fmt.Sprint(maxRebuildReports+1), args...)
	if err != nil {
		return err
	}
	type assumedRow struct {
		repo, start string
		amount      float64
		at          time.Time
	}
	assumed, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (assumedRow, error) {
		var a assumedRow
		err := row.Scan(&a.repo, &a.start, &a.amount, &a.at)
		a.at = a.at.UTC()
		return a, err
	})
	if err != nil {
		return err
	}
	if len(assumed) > maxRebuildReports {
		return fmt.Errorf("more than %d assumed rows to rebuild a level's buckets from", maxRebuildReports)
	}
	for _, a := range assumed {
		c, err := countFor(a.repo)
		if err != nil {
			return err
		}
		run := usageRun{repo: a.repo, start: a.start, key: key}
		if err := run.describe(ctx, tx); err != nil {
			return err
		}
		reps, err := run.reports(ctx, tx, c, 0, now)
		if err != nil {
			return err
		}
		totals := make([]float64, len(reps))
		for k, rr := range reps {
			totals[k] = rr.total
		}
		cap, err := run.cap(ctx, tx, c)
		if err != nil {
			return err
		}
		before := usage.Counted(totals)
		own, sh := usage.Added(before, before+math.Max(a.amount, 0), cap)
		n := own
		if shared {
			n = sh
		}
		add(run.tier, a.at, n, true)
	}

	keys := make([]bucketKey, 0, len(out))
	for k := range out {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b bucketKey) int {
		if d := a.at.Compare(b.at); d != 0 {
			return d
		}
		return strings.Compare(a.tier, b.tier)
	})
	for _, k := range keys {
		s := out[k]
		if _, err := tx.Exec(ctx, `INSERT INTO usage_buckets (level_kind, level_key, tier, bucket, reported, assumed)
			VALUES ($1, $2, $3, $4, GREATEST(0, $5::float8), GREATEST(0, $6::float8))
			ON CONFLICT (level_kind, lower(level_key), tier, bucket) DO UPDATE SET
				reported = GREATEST(0, usage_buckets.reported + $5::float8), assumed = GREATEST(0, usage_buckets.assumed + $6::float8)`,
			l.Kind, l.Key, k.tier, k.at, s.reported, s.assumed); err != nil {
			return err
		}
	}
	return nil
}

// ---- The dispatcher's reads and writes ---------------------------------
// docs/design/usage/README.md, "The dispatcher".

// AddStartReserved records start s and its reservation in one transaction,
// under the locks of the levels of chain (ReserveTx): two server copies
// can't both pass one budget. When the reservation no longer fits, nothing
// is written (Reserved.Held, with the hold) and the start is not recorded;
// the caller records the hold and sends nothing. A start ID the repository
// already used gives ErrStartIDTaken. The start is written first so the
// reservation reads its role and tier from it.
func (db *DB) AddStartReserved(ctx context.Context, s launcher.Start, chain ReserveChain, item ReserveItem) (Reserved, error) {
	item.StartID = s.ID
	var out Reserved
	err := pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		if err := insertStart(ctx, tx, s); err != nil {
			return err
		}
		r, err := ReserveTx(ctx, tx, chain, []ReserveItem{item})
		if err != nil {
			return err
		}
		out = r
		if r.Held {
			return errNotReserved // rolls the start back
		}
		return nil
	})
	if errors.Is(err, errNotReserved) {
		return out, nil
	}
	return out, err
}

// ReserveClaimTx reserves items for a claim, in tx: the claim's own
// transaction (lease.Changes.Within, run by Claims.Change once the claim
// is written), so the claim and its reservation commit together or not at
// all ("Claims under a budget write through"). tx must be the pgx.Tx
// Claims.Change passes. An item's StartID is kept only for a start of
// chain.Repo that is still in flight (recorded, with no final report and
// no assumed row): any other is an agent that polls, whose reservation
// counts in its repository's budgets and ends with its claim, so a name
// can't make a reservation that nothing ever ends. When Held, nothing was
// written and the caller refuses the claim (rolling tx back).
func ReserveClaimTx(ctx context.Context, tx any, chain ReserveChain, items []ReserveItem) (Reserved, error) {
	ptx, ok := tx.(pgx.Tx)
	if !ok || ptx == nil {
		return Reserved{}, errors.New("a claim's reservation needs the claims' database transaction")
	}
	items = slices.Clone(items)
	open := map[string]bool{}
	for i, it := range items {
		if it.ClaimID == "" {
			return Reserved{}, errors.New("a claim's reservation needs the claim's ID")
		}
		if it.StartID == "" {
			continue
		}
		in, seen := open[it.StartID]
		if !seen {
			var err error
			if in, err = runInFlightIn(ctx, ptx, chain.Repo, chainRepoKey(chain), it.StartID); err != nil {
				return Reserved{}, err
			}
			open[it.StartID] = in
		}
		if !in {
			items[i].StartID = ""
		}
	}
	return ReserveTx(ctx, ptx, chain, items)
}

// runInFlight is runInFlightIn with the repository's key read from the
// store.
func runInFlight(ctx context.Context, tx pgx.Tx, repo, start string) (bool, error) {
	return runInFlightIn(ctx, tx, repo, "", start)
}

// runInFlightIn says whether start is a start recorded in repo (key its
// level key, "" when not known; under an earlier name too, resolve) whose
// run hasn't ended: no final report and no assumed row.
func runInFlightIn(ctx context.Context, tx pgx.Tx, repo, key, start string) (bool, error) {
	run := usageRun{repo: repo, start: start}
	if err := run.resolve(ctx, tx, key); err != nil {
		return false, err
	}
	var open bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM launcher_starts WHERE lower(repo) = ANY($1) AND id = $2)
		AND NOT EXISTS (SELECT 1 FROM usage_reports WHERE lower(repo) = ANY($1) AND start_id = $2 AND start_id <> ''
			AND kind = 'final' AND ignored_at IS NULL)
		AND NOT EXISTS (SELECT 1 FROM usage_assumed WHERE lower(repo) = ANY($1) AND start_id = $2)`, run.names, start).Scan(&open)
	return open, err
}

// chainRepoKey is the key of chain's repository level, "" when it has none.
func chainRepoKey(chain ReserveChain) string {
	for _, b := range chain.Budgets {
		if b.Level.Kind == BudgetRepo && isRepoKey(b.Level.Key) {
			return b.Level.Key
		}
	}
	return ""
}

// errNotReserved rolls back AddStartReserved's transaction for a hold.
var errNotReserved = errors.New("the reservation didn't fit")
