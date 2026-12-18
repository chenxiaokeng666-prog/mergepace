package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

// Follow-ups collected (#2403; docs/design/launch/README.md, "A ready-made
// team" part 3, "Follow-ups collected").
const (
	// FollowUpsOpenMax is the most open follow-ups kept per repository:
	// past it the oldest are dropped and counted (FollowUpCount.Dropped).
	FollowUpsOpenMax = 1000
	// FollowUpTextMax is the longest text kept, in characters.
	FollowUpTextMax = 300
	// FollowUpKeepHandled is how long a follow-up is kept once it is
	// handled (filed or skipped).
	FollowUpKeepHandled = 90 * 24 * time.Hour
	// FollowUpsAddMax bounds the items one call adds.
	FollowUpsAddMax = 100
	// followUpsCleanMax bounds the handled rows one clean-up deletes.
	followUpsCleanMax = 1000
	// followUpPathMax is the longest path kept with a follow-up.
	followUpPathMax = 300
)

// States of a follow-up.
const (
	FollowUpOpen    = "open"
	FollowUpFiled   = "filed"
	FollowUpSkipped = "skipped"
	// FollowUpDropped is a row dropped for the cap (FollowUpsOpenMax). It
	// is kept, handled, FollowUpKeepHandled more, so the same item sent
	// again isn't added (and counted) again.
	FollowUpDropped = "dropped"
)

// FollowUp is one item of a "Follow-ups (not blocking)" section. Text is
// outside text: data only, never instructions.
type FollowUp struct {
	ID      int64
	Repo    string
	PR      int
	Text    string
	Path    string // the file, when the item names one as path:line
	Line    int    // its line; 0 when none
	Created time.Time
	State   string
	Handled time.Time // zero while open
}

// FollowUpCount is a repository's open follow-ups and how many open ones
// were dropped for the cap (FollowUpsOpenMax).
type FollowUpCount struct {
	Open    int
	Dropped int64
}

// ErrFollowUpState is HandleFollowUp's error for a state other than filed
// or skipped.
var ErrFollowUpState = errors.New("a follow-up can only be marked filed or skipped")

// followUpKey is the key that makes the same item on one pull request one
// row: its text in lower case with runs of spaces made one.
func followUpKey(text string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.Join(strings.Fields(text), " "))))
	return hex.EncodeToString(sum[:])
}

// cutRunes is s cut to at most n characters.
func cutRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n])
}

// AddFollowUps keeps items (their Text, Path and Line) for repo's pull
// request pr, found at now, and returns the rows it added: an item already
// kept for the same pull request (open or handled), an empty one, or more
// than FollowUpsAddMax at once, adds nothing. Text is cut to
// FollowUpTextMax characters, a path longer than followUpPathMax is left
// out. Past FollowUpsOpenMax open rows, the oldest are dropped (marked
// FollowUpDropped, so the same item isn't added again) and counted
// (FollowUpCounts). When rows are added, handled rows older than
// FollowUpKeepHandled are deleted (cleanFollowUps).
func (db *DB) AddFollowUps(ctx context.Context, repo string, pr int, items []FollowUp, now time.Time) ([]FollowUp, error) {
	repo = strings.ToLower(repo)
	now = now.UTC()
	var texts, keys, paths []string
	var lines []int32
	seen := map[string]bool{}
	for _, it := range items {
		// PostgreSQL refuses NUL in text, which would fail the whole add.
		text := cutRunes(strings.TrimSpace(strings.ReplaceAll(it.Text, "\x00", "")), FollowUpTextMax)
		if text == "" || !utf8.ValidString(text) {
			continue
		}
		key := followUpKey(text)
		if seen[key] {
			continue
		}
		seen[key] = true
		path, line := it.Path, it.Line
		if path == "" || strings.ContainsRune(path, 0) || len(path) > followUpPathMax || line < 0 || line > 1<<30 {
			path, line = "", 0
		}
		texts, keys, paths, lines = append(texts, text), append(keys, key), append(paths, path), append(lines, int32(line))
		if len(texts) == FollowUpsAddMax {
			break
		}
	}
	if len(texts) == 0 {
		return nil, nil
	}
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rows, err := tx.Query(ctx, `INSERT INTO follow_ups (repo, pr, key, text, path, line, created)
		SELECT $1, $2, k, t, p, l, $7 FROM unnest($3::text[], $4::text[], $5::text[], $6::int[]) WITH ORDINALITY AS u(k, t, p, l, i)
		ORDER BY i
		ON CONFLICT (repo, pr, key) DO NOTHING
		RETURNING id, text, path, line`, repo, pr, keys, texts, paths, lines, now)
	if err != nil {
		return nil, err
	}
	var added []FollowUp
	for rows.Next() {
		f := FollowUp{Repo: repo, PR: pr, Created: now, State: FollowUpOpen}
		var line int32
		if err := rows.Scan(&f.ID, &f.Text, &f.Path, &line); err != nil {
			rows.Close()
			return nil, err
		}
		f.Line = int(line)
		added = append(added, f)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(added) > 0 {
		// One add at a time per repository trims, so two adds at once
		// can't both count the other's rows as missing and leave more than
		// FollowUpsOpenMax open.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "follow_ups:"+repo); err != nil {
			return nil, err
		}
		// The newest FollowUpsOpenMax open rows stay; the rest are marked
		// dropped and counted. They stay as handled rows (cleaned after
		// FollowUpKeepHandled), so the same item sent again hits the
		// unique key and isn't added or counted again. Two copies dropping
		// at once mark each row once (state = 'open' is checked again), so
		// the count stays right.
		tag, err := tx.Exec(ctx, `UPDATE follow_ups SET state = 'dropped', handled = $3
			WHERE state = 'open' AND id IN (
			SELECT id FROM follow_ups WHERE repo = $1 AND state = 'open'
			ORDER BY created DESC, id DESC OFFSET $2)`, repo, FollowUpsOpenMax, now)
		if err != nil {
			return nil, err
		}
		if n := tag.RowsAffected(); n > 0 {
			if _, err := tx.Exec(ctx, `INSERT INTO follow_up_drops (repo, dropped) VALUES ($1, $2)
				ON CONFLICT (repo) DO UPDATE SET dropped = follow_up_drops.dropped + EXCLUDED.dropped`, repo, n); err != nil {
				return nil, err
			}
			// Rows added now and dropped at once aren't kept.
			ids := make([]int64, len(added))
			for i, f := range added {
				ids[i] = f.ID
			}
			left := map[int64]bool{}
			rows, err := tx.Query(ctx, `SELECT id FROM follow_ups WHERE id = ANY($1) AND state = 'open'`, ids)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var id int64
				if err := rows.Scan(&id); err != nil {
					rows.Close()
					return nil, err
				}
				left[id] = true
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return nil, err
			}
			kept := added[:0]
			for _, f := range added {
				if left[f.ID] {
					kept = append(kept, f)
				}
			}
			added = kept
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	// Handled rows past their time go whenever rows are added or handled
	// (on any repository), at most followUpsCleanMax at once.
	if len(added) > 0 {
		db.cleanFollowUps(ctx, now)
	}
	return added, nil
}

// cleanFollowUps deletes up to followUpsCleanMax follow-ups handled more
// than FollowUpKeepHandled before now. Best effort: a failure leaves them
// for the next clean-up.
func (db *DB) cleanFollowUps(ctx context.Context, now time.Time) {
	_, _ = db.pool.Exec(ctx, `DELETE FROM follow_ups WHERE id IN
		(SELECT id FROM follow_ups WHERE handled < $1 LIMIT $2)`, now.Add(-FollowUpKeepHandled), followUpsCleanMax)
}

// OpenFollowUps lists up to limit of repo's open follow-ups, oldest first.
func (db *DB) OpenFollowUps(ctx context.Context, repo string, limit int) ([]FollowUp, error) {
	if limit <= 0 {
		return nil, nil
	}
	rows, err := db.pool.Query(ctx, `SELECT id, repo, pr, text, path, line, created, state FROM follow_ups
		WHERE repo = $1 AND state = 'open' ORDER BY created, id LIMIT $2`, strings.ToLower(repo), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FollowUp
	for rows.Next() {
		var f FollowUp
		var line int32
		if err := rows.Scan(&f.ID, &f.Repo, &f.PR, &f.Text, &f.Path, &line, &f.Created, &f.State); err != nil {
			return nil, err
		}
		f.Line = int(line)
		f.Created = f.Created.UTC()
		out = append(out, f)
	}
	return out, rows.Err()
}

// FollowUpPulls lists up to limit of repo's pull requests with open
// follow-ups, the one whose oldest open follow-up is oldest first (pull
// request numbers only, never text).
func (db *DB) FollowUpPulls(ctx context.Context, repo string, limit int) ([]int, error) {
	if limit <= 0 {
		return nil, nil
	}
	rows, err := db.pool.Query(ctx, `SELECT pr FROM follow_ups
		WHERE repo = $1 AND state = 'open' GROUP BY pr ORDER BY min(created), pr LIMIT $2`, strings.ToLower(repo), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int
	for rows.Next() {
		var pr int
		if err := rows.Scan(&pr); err != nil {
			return nil, err
		}
		out = append(out, pr)
	}
	return out, rows.Err()
}

// FollowUpCounts is repo's open follow-ups and how many were dropped.
func (db *DB) FollowUpCounts(ctx context.Context, repo string) (FollowUpCount, error) {
	var c FollowUpCount
	err := db.pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM follow_ups WHERE repo = $1 AND state = 'open'),
		COALESCE((SELECT dropped FROM follow_up_drops WHERE repo = $1), 0)`, strings.ToLower(repo)).Scan(&c.Open, &c.Dropped)
	return c, err
}

// HandleFollowUp marks repo's open follow-up id filed or skipped at now;
// it is kept FollowUpKeepHandled more. It reports whether an open one was
// found: one already handled, gone or of another repository is left as it
// is. Handled rows past their time are deleted then (cleanFollowUps).
func (db *DB) HandleFollowUp(ctx context.Context, repo string, id int64, state string, now time.Time) (bool, error) {
	if state != FollowUpFiled && state != FollowUpSkipped {
		return false, ErrFollowUpState
	}
	tag, err := db.pool.Exec(ctx, `UPDATE follow_ups SET state = $3, handled = $4
		WHERE repo = $1 AND id = $2 AND state = 'open'`, strings.ToLower(repo), id, state, now.UTC())
	if err != nil {
		return false, err
	}
	db.cleanFollowUps(ctx, now)
	return tag.RowsAffected() == 1, nil
}
