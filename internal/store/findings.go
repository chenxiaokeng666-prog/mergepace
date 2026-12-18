package store

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// Repeated findings (#868; docs/design/launch/README.md, "A ready-made
// team" part 3, "Repeated findings become rules"): the file patterns the
// blocking findings of writers' "Request changes" comments name, kept only
// as long as counting needs them.
const (
	// FindingsKeep is how long a review's patterns are kept: the design's
	// window ("3 or more reviews in 14 days").
	FindingsKeep = 14 * 24 * time.Hour
	// FindingsMax is the most rows kept per repository: past it the
	// oldest go.
	FindingsMax = 1000
	// FindingPatternsMax is the most patterns one review adds.
	FindingPatternsMax = 20
	// findingPatternMax is the longest pattern kept.
	findingPatternMax = 300
	// findingReviewMax is the longest review key kept.
	findingReviewMax = 100
	// findingsCleanMax bounds the old rows one clean-up deletes.
	findingsCleanMax = 1000
)

// findingsCleanRepos bounds the other repositories one clean-up visits.
const findingsCleanRepos = 10

// FindingCount is one file pattern's blocking findings since a time: in
// how many pull requests' reviews (each pull request counts once, however
// many reviews or rounds named the pattern on it), on which pull requests
// (newest first).
type FindingCount struct {
	Pattern string
	Reviews int // the pull requests whose reviews named it
	PRs     []int
	Last    time.Time // the newest review's time
	Saved   time.Time // when its newest row was saved
}

// findingsLock takes repo's review findings lock for tx: adds, trims,
// clean-ups and gives of one repository run one at a time, and each
// transaction takes it first and takes no other, so they can't deadlock.
func findingsLock(ctx context.Context, tx pgx.Tx, repo string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "review_findings:"+repo)
	return err
}

// AddReviewFindings keeps patterns, the file patterns of the blocking
// findings of one review (review: a key for it, unique in repo) on repo's
// pull request pr, written at at, saved at now. A pattern already kept
// for the same review (it keeps its first saved time), an empty or too
// long one, or one past FindingPatternsMax adds nothing. It returns how
// many rows were added. Past FindingsMax rows in the repository the
// oldest are deleted; rows older than FindingsKeep (before now) are
// deleted whenever rows are added, each repository's under its lock.
func (db *DB) AddReviewFindings(ctx context.Context, repo string, pr int, review string, patterns []string, at, now time.Time) (int, error) {
	repo = strings.ToLower(repo)
	review = strings.TrimSpace(review)
	if review == "" || len(review) > findingReviewMax || strings.ContainsRune(review, 0) {
		return 0, nil
	}
	at, now = at.UTC(), now.UTC()
	if at.After(now) {
		at = now
	}
	if at.Before(now.Add(-FindingsKeep)) {
		return 0, nil // too old to count
	}
	var keep []string
	seen := map[string]bool{}
	for _, p := range patterns {
		p = strings.TrimSpace(p)
		if p == "" || len(p) > findingPatternMax || strings.ContainsRune(p, 0) || !utf8.ValidString(p) || seen[p] {
			continue
		}
		seen[p] = true
		keep = append(keep, p)
		if len(keep) == FindingPatternsMax {
			break
		}
	}
	if len(keep) == 0 {
		return 0, nil
	}
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// One add at a time per repository, so two adds at once can't leave
	// more than FindingsMax rows.
	if err := findingsLock(ctx, tx, repo); err != nil {
		return 0, err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO review_findings (repo, pr, review, pattern, at, saved)
		SELECT $1, $2, $3, p, $5, $6 FROM unnest($4::text[]) AS u(p)
		ON CONFLICT (repo, review, pattern) DO NOTHING`, repo, pr, review, keep, at, now)
	if err != nil {
		return 0, err
	}
	added := int(tag.RowsAffected())
	if added > 0 {
		if _, err := tx.Exec(ctx, `DELETE FROM review_findings WHERE repo = $1 AND (review, pattern) IN (
			SELECT review, pattern FROM review_findings WHERE repo = $1
			ORDER BY at DESC, review DESC, pattern DESC OFFSET $2)`, repo, FindingsMax); err != nil {
			return 0, err
		}
		if err := cleanFindingsOf(ctx, tx, repo, now); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	if added > 0 {
		db.cleanReviewFindings(ctx, repo, now)
	}
	return added, nil
}

// cleanFindingsOf deletes up to findingsCleanMax of repo's rows older
// than FindingsKeep before now, and its given rows no count can need any
// more (saved before then: every row counted was saved later). tx holds
// repo's lock.
func cleanFindingsOf(ctx context.Context, tx pgx.Tx, repo string, now time.Time) error {
	old := now.Add(-FindingsKeep)
	if _, err := tx.Exec(ctx, `DELETE FROM review_findings WHERE repo = $1 AND (review, pattern) IN
		(SELECT review, pattern FROM review_findings WHERE repo = $1 AND at < $2 LIMIT $3)`, repo, old, findingsCleanMax); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM review_findings_given WHERE repo = $1 AND (pattern, start_id) IN
		(SELECT pattern, start_id FROM review_findings_given WHERE repo = $1 AND saved < $2 LIMIT $3)`, repo, old, findingsCleanMax)
	return err
}

// cleanReviewFindings cleans the old rows of up to findingsCleanRepos
// other repositories than done (whose rows its add just cleaned), each in
// its own transaction under its lock. Best effort: a failure leaves them
// for the next clean-up, and RepeatedFindings never counts them.
func (db *DB) cleanReviewFindings(ctx context.Context, done string, now time.Time) {
	rows, err := db.pool.Query(ctx, `SELECT DISTINCT repo FROM review_findings WHERE at < $1 AND repo <> $2 LIMIT $3`,
		now.Add(-FindingsKeep), done, findingsCleanRepos)
	if err != nil {
		return
	}
	repos, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return
	}
	for _, repo := range repos {
		if ctx.Err() != nil {
			return
		}
		_ = db.cleanFindingsRepo(ctx, repo, now)
	}
}

// cleanFindingsRepo cleans repo's old rows under its lock.
func (db *DB) cleanFindingsRepo(ctx context.Context, repo string, now time.Time) error {
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := findingsLock(ctx, tx, repo); err != nil {
		return err
	}
	if err := cleanFindingsOf(ctx, tx, repo, now); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// findingsCounts is the query RepeatedFindings and GiveRepeatedFindings
// share: $1 repo, $2 since, $3 min, $4 limit, $5 newer, and $6, $7 the
// start being given them (” and the zero time: none). Each pull request
// counts once per pattern; a pattern is listed only when a row was saved
// after newer and after the newest saved time earlier starts (made before
// $7, not $6) received for it.
const findingsCounts = `WITH p AS (
		SELECT pattern, pr, max(at) AS at, max(saved) AS saved
		FROM review_findings WHERE repo = $1 AND at >= $2 GROUP BY pattern, pr
	), c AS (
		SELECT pattern, count(*) AS n, max(at) AS last, max(saved) AS saved,
			(array_agg(pr ORDER BY at DESC, pr DESC))[1:10] AS prs
		FROM p GROUP BY pattern
	), g AS (
		SELECT pattern, max(saved) AS saved FROM review_findings_given
		WHERE repo = $1 AND $6 <> '' AND start_id <> $6 AND start_at < $7 GROUP BY pattern
	)
	SELECT c.pattern, c.n, c.last, c.saved, c.prs FROM c LEFT JOIN g ON g.pattern = c.pattern
	WHERE c.n >= $3 AND c.saved > $5 AND (g.saved IS NULL OR c.saved > g.saved)
	ORDER BY c.n DESC, c.last DESC, c.pattern LIMIT $4`

// RepeatedFindings lists up to limit of repo's file patterns with blocking
// findings in at least min pull requests since since, the most first
// (then the newest), each with its pull requests (newest first, at most
// 10). Only patterns with a row saved after newer are listed; the zero
// time lists them all.
func (db *DB) RepeatedFindings(ctx context.Context, repo string, since, newer time.Time, min, limit int) ([]FindingCount, error) {
	if limit <= 0 {
		return nil, nil
	}
	return queryFindings(ctx, db.pool, strings.ToLower(repo), since, newer, min, limit, "", time.Time{})
}

// GiveRepeatedFindings is RepeatedFindings (newer: any) for the planner
// start startID, made at startAt, calling in now: only patterns with a
// row saved after the newest one an earlier start (made before startAt)
// received are listed, and the start is recorded as having received
// them, so later starts get them only once another review is saved. Only
// a start that called in and got them counts; asking again for the same
// start gives them again.
func (db *DB) GiveRepeatedFindings(ctx context.Context, repo, startID string, startAt, since time.Time, min, limit int) ([]FindingCount, error) {
	startID = strings.TrimSpace(startID)
	if limit <= 0 || startID == "" || len(startID) > findingReviewMax || strings.ContainsRune(startID, 0) {
		return nil, nil
	}
	repo = strings.ToLower(repo)
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := findingsLock(ctx, tx, repo); err != nil {
		return nil, err
	}
	out, err := queryFindings(ctx, tx, repo, since, time.Time{}, min, limit, startID, startAt.UTC())
	if err != nil || len(out) == 0 {
		return nil, err
	}
	pats := make([]string, len(out))
	saved := make([]time.Time, len(out))
	for i, f := range out {
		pats[i], saved[i] = f.Pattern, f.Saved
	}
	if _, err := tx.Exec(ctx, `INSERT INTO review_findings_given (repo, pattern, start_id, start_at, saved)
		SELECT $1, p, $2, $3, s FROM unnest($4::text[], $5::timestamptz[]) AS u(p, s)
		ON CONFLICT (repo, pattern, start_id) DO UPDATE SET saved = GREATEST(review_findings_given.saved, EXCLUDED.saved)`,
		repo, startID, startAt.UTC(), pats, saved); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return out, nil
}

// findingsQuerier is a pool or a transaction.
type findingsQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func queryFindings(ctx context.Context, q findingsQuerier, repo string, since, newer time.Time, min, limit int, startID string, startAt time.Time) ([]FindingCount, error) {
	if min < 1 {
		min = 1
	}
	rows, err := q.Query(ctx, findingsCounts, repo, since.UTC(), min, limit, newer.UTC(), startID, startAt)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FindingCount
	for rows.Next() {
		var f FindingCount
		var prs []int32
		if err := rows.Scan(&f.Pattern, &f.Reviews, &f.Last, &f.Saved, &prs); err != nil {
			return nil, err
		}
		f.Last, f.Saved = f.Last.UTC(), f.Saved.UTC()
		for _, p := range prs {
			f.PRs = append(f.PRs, int(p))
		}
		out = append(out, f)
	}
	return out, rows.Err()
}
