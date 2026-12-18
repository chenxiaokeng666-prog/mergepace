package store

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mergepace/mergepace/internal/config"
)

// Auto suggestions (docs/design/stats/README.md, "Suggestions that act",
// kind 2; #4933): the ticks on which each one held at a repository, and the
// changes Mergepace made for them. Saved, so a restart or another server
// copy goes on from them (Save, don't recompute).

// SuggestionKey is one auto suggestion at a repository: its rule
// (stats.SuggestFileClash, stats.SuggestWaitsOnTask) and what its change
// adds (the file, the task).
type SuggestionKey struct{ Rule, Target string }

// SuggestionSeen is what is saved about one auto suggestion at a
// repository.
type SuggestionSeen struct {
	// HeldSince is the first tick of the ticks in a row it held on, and
	// LastSeen the last.
	HeldSince, LastSeen time.Time
	// Applied: its change has a saved row, made or being made by a copy
	// (claimed less than SuggestionClaimFor ago). A claim left unfinished
	// longer doesn't count, so a later tick takes it over.
	Applied bool
}

// Limits of the saved suggestions.
const (
	// MaxSuggestionTicks is the most auto suggestions one tick saves for a
	// repository (Suggest gives at most one per rule).
	MaxSuggestionTicks = 50
	// SuggestionTicksKeep is how long a repository's tick rows stay after
	// its last tick (a repository that stopped being refreshed).
	SuggestionTicksKeep = 30 * 24 * time.Hour
	// SuggestionClaimFor is how long a claim on a change stays a copy's
	// when it doesn't finish (it stopped mid-way): then another may take
	// it.
	SuggestionClaimFor = 10 * time.Minute
)

// ErrSuggestionClaimLost is FinishSuggestion's answer when the claim isn't
// this copy's any more (finished, dropped or taken over).
var ErrSuggestionClaimLost = errors.New("store: the claim on this suggestion's change was lost")

// SaveSuggestionTicks saves, in one transaction, that the auto suggestions
// held held on repo's tick at now: each keeps the time it first held in
// this run of ticks, and its last tick becomes now (never earlier). Every
// other of repo's rows is dropped: a tick on which one didn't hold starts
// it again. It gives each held one what is saved for it, with Applied set
// when its change was made or a copy is making it (SuggestionSeen). At most MaxSuggestionTicks are kept.
func (db *DB) SaveSuggestionTicks(ctx context.Context, repo string, held []SuggestionKey, now time.Time) (map[SuggestionKey]SuggestionSeen, error) {
	key := strings.ToLower(strings.TrimSpace(repo))
	if key == "" {
		return nil, errors.New("store: suggestion ticks need a repository")
	}
	if len(held) > MaxSuggestionTicks {
		held = held[:MaxSuggestionTicks]
	}
	rules, targets := make([]string, 0, len(held)), make([]string, 0, len(held))
	for _, k := range held {
		rules, targets = append(rules, k.Rule), append(targets, k.Target)
	}
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `DELETE FROM suggestion_ticks WHERE repo = $1
		AND (rule, target) NOT IN (SELECT * FROM unnest($2::text[], $3::text[]))`, key, rules, targets); err != nil {
		return nil, err
	}
	at := now.UTC()
	if _, err := tx.Exec(ctx, `INSERT INTO suggestion_ticks (repo, rule, target, held_since, last_seen)
		SELECT $1, r, t, $4, $4 FROM unnest($2::text[], $3::text[]) AS k(r, t)
		ON CONFLICT (repo, rule, target) DO UPDATE SET
			held_since = LEAST(suggestion_ticks.held_since, EXCLUDED.held_since),
			last_seen  = GREATEST(suggestion_ticks.last_seen, EXCLUDED.last_seen)`, key, rules, targets, at); err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT t.rule, t.target, t.held_since, t.last_seen,
			EXISTS (SELECT 1 FROM suggestions_applied a WHERE a.repo = t.repo AND a.rule = t.rule AND a.target = t.target
				AND (a.applied_at IS NOT NULL OR a.claimed_at >= $2))
		FROM suggestion_ticks t WHERE t.repo = $1`, key, at.Add(-SuggestionClaimFor))
	if err != nil {
		return nil, err
	}
	out := map[SuggestionKey]SuggestionSeen{}
	for rows.Next() {
		var k SuggestionKey
		var s SuggestionSeen
		if err := rows.Scan(&k.Rule, &k.Target, &s.HeldSince, &s.LastSeen, &s.Applied); err != nil {
			rows.Close()
			return nil, err
		}
		s.HeldSince, s.LastSeen = s.HeldSince.UTC(), s.LastSeen.UTC()
		out[k] = s
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, tx.Commit(ctx)
}

// DeleteOldSuggestionTicks drops the tick rows of repositories not
// refreshed for SuggestionTicksKeep, and their routing.first as last seen
// (SeeFirst): every removal it saved is older than that too.
func (db *DB) DeleteOldSuggestionTicks(ctx context.Context, now time.Time) (int64, error) {
	old := now.Add(-SuggestionTicksKeep).UTC()
	tag, err := db.pool.Exec(ctx, `DELETE FROM suggestion_ticks WHERE last_seen < $1`, old)
	if err != nil {
		return 0, err
	}
	if _, err := db.pool.Exec(ctx, `DELETE FROM suggestion_first_seen WHERE seen_at < $1`, old); err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// maxFirstSeen bounds the tasks SeeFirst keeps (routing.first lists at
// most config.MaxFirst).
const maxFirstSeen = 50

// FirstSeen is what SeeFirst knows of a repository's routing.first.
type FirstSeen struct {
	// RemovedAt is the latest time a task was taken off it by anything
	// but Mergepace's own change (zero: none seen).
	RemovedAt time.Time
	// Ours are its tasks Mergepace itself handed out first, as it saved
	// them (with their end): those aren't by hand.
	Ours []config.FirstTask
}

// SeeFirst saves list as repo's routing.first seen at now, and gives what
// is known of it (FirstSeen). routing.first keeps no history, so this is
// how a task a person took off by hand counts as a change by hand:
//   - a task seen before and missing from list was taken off at now, or
//     at its end when that was earlier (it could be taken off any time
//     until then): never later than it was, so a by-hand change is never
//     missed (fail closed);
//   - added is set when list is what Mergepace itself just saved, handing
//     added out first: its save drops the tasks that ended, which then
//     aren't counted, and added joins Ours;
//   - while nothing is saved for repo, nothing is known of what was taken
//     off before: lastSaved, when repo's settings were last saved by
//     anyone (any removal is a save, so it is no earlier than the last
//     one), counts instead.
//
// Ours keeps only the tasks still in list, with the same end.
func (db *DB) SeeFirst(ctx context.Context, repo string, list []config.FirstTask, lastSaved time.Time, added *config.FirstTask, now time.Time) (FirstSeen, error) {
	key := strings.ToLower(strings.TrimSpace(repo))
	if key == "" {
		return FirstSeen{}, errors.New("store: routing.first as seen needs a repository")
	}
	if len(list) > maxFirstSeen {
		list = list[:maxFirstSeen]
	}
	at := now.UTC()
	var removed time.Time
	later := func(t time.Time) {
		if t.After(removed) {
			removed = t.UTC()
		}
	}
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return FirstSeen{}, err
	}
	defer tx.Rollback(ctx)
	var b, o []byte
	var seen, ours []config.FirstTask
	err = tx.QueryRow(ctx, `SELECT tasks, ours FROM suggestion_first_seen WHERE repo = $1 FOR UPDATE`, key).Scan(&b, &o)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		later(lastSaved)
	case err != nil:
		return FirstSeen{}, err
	default:
		if json.Unmarshal(b, &seen) != nil || json.Unmarshal(o, &ours) != nil {
			// Unreadable: as if a task was taken off now (fail closed).
			seen, ours, removed = nil, nil, at
		}
	}
	for _, f := range seen {
		if slices.ContainsFunc(list, func(n config.FirstTask) bool { return strings.EqualFold(n.Ref, f.Ref) }) {
			continue
		}
		if added != nil && !f.Until.After(at) {
			continue // ended: Mergepace's save dropped it
		}
		if f.Until.Before(at) {
			later(f.Until)
		} else {
			later(at)
		}
	}
	same := func(x, y config.FirstTask) bool { return strings.EqualFold(x.Ref, y.Ref) && x.Until.Equal(y.Until) }
	keptOurs := make([]config.FirstTask, 0, len(ours)+1)
	for _, f := range ours {
		if slices.ContainsFunc(list, func(n config.FirstTask) bool { return same(n, f) }) &&
			(added == nil || !strings.EqualFold(added.Ref, f.Ref)) {
			keptOurs = append(keptOurs, f)
		}
	}
	if added != nil {
		keptOurs = append(keptOurs, *added)
	}
	var keep any // NULL when nothing was taken off
	if !removed.IsZero() {
		keep = removed
	}
	tasks, err := json.Marshal(list)
	if err != nil {
		return FirstSeen{}, err
	}
	oursJSON, err := json.Marshal(keptOurs)
	if err != nil {
		return FirstSeen{}, err
	}
	var out *time.Time
	if err := tx.QueryRow(ctx, `INSERT INTO suggestion_first_seen (repo, tasks, ours, seen_at, removed_at) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (repo) DO UPDATE SET tasks = EXCLUDED.tasks, ours = EXCLUDED.ours, seen_at = EXCLUDED.seen_at,
			removed_at = GREATEST(suggestion_first_seen.removed_at, EXCLUDED.removed_at)
		RETURNING removed_at`, key, string(tasks), string(oursJSON), at, keep).Scan(&out); err != nil {
		return FirstSeen{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return FirstSeen{}, err
	}
	fs := FirstSeen{Ours: keptOurs}
	if out != nil {
		fs.RemovedAt = out.UTC()
	}
	return fs, nil
}

// SuggestionApplied is one change Mergepace made for an auto suggestion.
type SuggestionApplied struct {
	ID      int64
	Repo    string // lower case
	Rule    string
	Target  string
	Setting string
	// Before is the repository's own value before the change (JSON; nil
	// when it set none), and After its value after.
	Before, After json.RawMessage
	// Changed is false when the change was in force already (nothing was
	// saved, and there is nothing to undo).
	Changed bool
	// Because is the numbers behind it ("Most pull requests at once: 4"),
	// empty for a row saved before they were kept.
	Because   string
	AppliedAt time.Time
	UndoUntil time.Time
	// Notified: the admins' notice of the change was delivered, or held
	// by away mode (the digest says it then). One whose delivery failed
	// stays false, and the next tick delivers it (#4993).
	Notified bool
}

// SuggestionClaim is a copy's claim on making a change: its row, and the
// time it was claimed, which only this claim has (a copy that takes a
// claim over claims it anew), so a stalled copy can't finish, note or drop
// a claim another copy holds now.
type SuggestionClaim struct {
	ID        int64
	ClaimedAt time.Time
	// Noted: an earlier copy noted the change it was saving
	// (NoteSuggestion) and stopped before it finished; Before and After
	// are the values it noted (nil: none set).
	Noted         bool
	Before, After json.RawMessage
}

// ClaimSuggestion claims making key's change at repo, to setting, at now:
// ok is false when its row is saved already, made or claimed by a copy
// less than SuggestionClaimFor ago. Then the change isn't made again.
// Taking over an older unfinished claim keeps what its copy noted.
func (db *DB) ClaimSuggestion(ctx context.Context, repo string, key SuggestionKey, setting string, now time.Time) (c SuggestionClaim, ok bool, err error) {
	r := strings.ToLower(strings.TrimSpace(repo))
	if r == "" || key.Rule == "" || key.Target == "" || setting == "" {
		return SuggestionClaim{}, false, errors.New("store: a suggestion's change needs its repository, rule, target and setting")
	}
	at := now.UTC()
	var before, after []byte
	err = db.pool.QueryRow(ctx, `INSERT INTO suggestions_applied (repo, rule, target, setting, claimed_at)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (repo, rule, target) DO UPDATE SET claimed_at = EXCLUDED.claimed_at, setting = EXCLUDED.setting
			WHERE suggestions_applied.applied_at IS NULL AND suggestions_applied.claimed_at < $6
		RETURNING id, claimed_at, noted, value_before, value_after`, r, key.Rule, key.Target, setting, at, at.Add(-SuggestionClaimFor)).
		Scan(&c.ID, &c.ClaimedAt, &c.Noted, &before, &after)
	if errors.Is(err, pgx.ErrNoRows) {
		return SuggestionClaim{}, false, nil
	}
	if err != nil {
		return SuggestionClaim{}, false, err
	}
	if c.Noted {
		c.Before, c.After = before, after
	}
	return c, true, nil
}

// NoteSuggestion saves, before the setting is saved, the repository's own
// value before and after the change c makes (nil: none set), so a copy
// that takes the claim over when this one stops before FinishSuggestion
// still has the value Undo needs.
// ErrSuggestionClaimLost: the claim isn't held any more.
func (db *DB) NoteSuggestion(ctx context.Context, c SuggestionClaim, before, after any) error {
	b, err := jsonOrNull(before)
	if err != nil {
		return err
	}
	a, err := jsonOrNull(after)
	if err != nil {
		return err
	}
	tag, err := db.pool.Exec(ctx, `UPDATE suggestions_applied SET value_before = $3, value_after = $4, noted = true
		WHERE id = $1 AND claimed_at = $2 AND applied_at IS NULL`, c.ID, c.ClaimedAt, b, a)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrSuggestionClaimLost
	}
	return nil
}

// FinishSuggestion saves that the change claimed by c was made at at: the
// repository's own value before and after (nil: none set), whether it
// changed anything, the numbers behind it (because) and until when Undo is
// offered.
// ErrSuggestionClaimLost: the claim isn't held any more (finished,
// dropped or taken over by another copy).
func (db *DB) FinishSuggestion(ctx context.Context, c SuggestionClaim, before, after any, changed bool, because string, at, undoUntil time.Time) error {
	b, err := jsonOrNull(before)
	if err != nil {
		return err
	}
	a, err := jsonOrNull(after)
	if err != nil {
		return err
	}
	tag, err := db.pool.Exec(ctx, `UPDATE suggestions_applied SET value_before = $3, value_after = $4, changed = $5,
			applied_at = $6, undo_until = $7, because = $8
		WHERE id = $1 AND claimed_at = $2 AND applied_at IS NULL`, c.ID, c.ClaimedAt, b, a, changed, at.UTC(), undoUntil.UTC(), because)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrSuggestionClaimLost
	}
	return nil
}

// jsonOrNull is v as JSON for a jsonb column, nil for SQL NULL when v is
// nil.
func jsonOrNull(v any) (any, error) {
	if v == nil {
		return nil, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

// DropSuggestionClaim gives the claim c back when its change wasn't made
// (the setting couldn't be read or saved), so the next tick tries again.
// keepNote keeps the row and what an earlier copy noted (its change may be
// in force; the next copy finds out), only releasing the claim; otherwise
// the row goes. A finished change, or a claim another copy holds now,
// stays.
func (db *DB) DropSuggestionClaim(ctx context.Context, c SuggestionClaim, keepNote bool) error {
	if keepNote {
		_, err := db.pool.Exec(ctx, `UPDATE suggestions_applied SET claimed_at = 'epoch'
			WHERE id = $1 AND claimed_at = $2 AND applied_at IS NULL`, c.ID, c.ClaimedAt)
		return err
	}
	_, err := db.pool.Exec(ctx, `DELETE FROM suggestions_applied WHERE id = $1 AND claimed_at = $2 AND applied_at IS NULL`, c.ID, c.ClaimedAt)
	return err
}

// maxSuggestionsApplied bounds SuggestionsApplied.
const maxSuggestionsApplied = 200

// SuggestionsApplied lists repo's changes made for auto suggestions, the
// newest first (at most 200); claims not finished aren't listed.
func (db *DB) SuggestionsApplied(ctx context.Context, repo string) ([]SuggestionApplied, error) {
	rows, err := db.pool.Query(ctx, `SELECT id, repo, rule, target, setting, value_before, value_after, changed, because, applied_at, undo_until, notified
		FROM suggestions_applied WHERE repo = $1 AND applied_at IS NOT NULL ORDER BY applied_at DESC, id DESC LIMIT $2`,
		strings.ToLower(strings.TrimSpace(repo)), maxSuggestionsApplied)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SuggestionApplied
	for rows.Next() {
		var a SuggestionApplied
		var before, after []byte
		if err := rows.Scan(&a.ID, &a.Repo, &a.Rule, &a.Target, &a.Setting, &before, &after, &a.Changed, &a.Because, &a.AppliedAt, &a.UndoUntil, &a.Notified); err != nil {
			return nil, err
		}
		a.Before, a.After = before, after
		a.AppliedAt, a.UndoUntil = a.AppliedAt.UTC(), a.UndoUntil.UTC()
		out = append(out, a)
	}
	return out, rows.Err()
}

// MarkSuggestionNotified saves that the notice of repo's change id was
// delivered (or held by away mode), so no tick or other server copy
// delivers it again. A claim not finished, or another repository's id,
// changes nothing.
func (db *DB) MarkSuggestionNotified(ctx context.Context, repo string, id int64) error {
	_, err := db.pool.Exec(ctx, `UPDATE suggestions_applied SET notified = true WHERE id = $1 AND repo = $2 AND applied_at IS NOT NULL`,
		id, strings.ToLower(strings.TrimSpace(repo)))
	return err
}

// DropSuggestionApplied removes repo's saved change id once a person undid
// it (the Report's Undo, #4935): its Undo isn't offered again, and the
// digest and the status issue stop saying it. The person's own change of
// the setting, kept in the setting's history, is what keeps the rule from
// being applied there again for 30 days. ok is false when no such change
// is saved (undone already).
func (db *DB) DropSuggestionApplied(ctx context.Context, repo string, id int64) (ok bool, err error) {
	tag, err := db.pool.Exec(ctx, `DELETE FROM suggestions_applied WHERE id = $1 AND repo = $2 AND applied_at IS NOT NULL`,
		id, strings.ToLower(strings.TrimSpace(repo)))
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}
