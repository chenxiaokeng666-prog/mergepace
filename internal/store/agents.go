package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mergepace/mergepace/internal/agents"
)

// The agents seen per repository (agents.Store, #157), read and written
// straight away so every server copy sees the same names and acceptances.

var _ agents.Store = (*DB)(nil)

// agentsLock is the first key of the agents' advisory locks (the second is
// the repository's).
const agentsLock int32 = 0x61677473 // "agts"

const agentColumns = `name, login, via, first_seen, last_seen, accepted_by, accepted_at, key_id`

func scanAgent(row pgx.Row) (agents.Agent, error) {
	var a agents.Agent
	var at *time.Time
	var key *string
	if err := row.Scan(&a.Name, &a.Login, &a.Via, &a.FirstSeen, &a.LastSeen, &a.AcceptedBy, &at, &key); err != nil {
		return agents.Agent{}, err
	}
	if key != nil {
		a.KeyID = *key
	}
	a.FirstSeen, a.LastSeen = a.FirstSeen.UTC(), a.LastSeen.UTC()
	if at != nil {
		a.AcceptedAt = at.UTC()
	}
	return a, nil
}

// NoteAgent implements agents.Store. A newer call with a key sets key_id; one
// without (a.KeyID "") keeps it. A newer call with another key takes the
// tier saved for that key on another agent in repo, if any (NoteKeyTier),
// else none; so does one with the same key when the row's tier was saved
// for another key (an older copy changed the key and kept it), and a new
// row starts with it. A new name drops the names beyond agents.MaxPerRepo
// (agents.Store says which go first), under the repository's advisory
// lock, so two copies adding names at once keep the bound.
func (db *DB) NoteAgent(ctx context.Context, repo string, a agents.Agent) (bool, error) {
	repo = strings.ToLower(repo)
	first := false
	err := pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		// k: the tier saved for the call's key on another agent in repo.
		// fresh: the row takes the call's key and k's tier.
		const fresh = `EXCLUDED.last_seen > agents_seen.last_seen AND EXCLUDED.key_id IS NOT NULL AND
			(EXCLUDED.key_id IS DISTINCT FROM agents_seen.key_id OR
				(agents_seen.tier_key IS DISTINCT FROM agents_seen.key_id AND EXCLUDED.tier IS NOT NULL))`
		err := tx.QueryRow(ctx, `WITH k AS (SELECT tier FROM agents_seen
				WHERE repo = $1 AND key_id = NULLIF($7, '') AND tier_key = key_id AND tier IS NOT NULL
				ORDER BY last_seen DESC LIMIT 1)
			INSERT INTO agents_seen (repo, name, login, via, first_seen, last_seen, key_id, tier, tier_key)
			VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7, ''), (SELECT tier FROM k), (SELECT NULLIF($7, '') FROM k))
			ON CONFLICT (repo, name) DO UPDATE SET
				login = CASE WHEN EXCLUDED.last_seen > agents_seen.last_seen THEN EXCLUDED.login ELSE agents_seen.login END,
				via = CASE WHEN EXCLUDED.last_seen > agents_seen.last_seen THEN EXCLUDED.via ELSE agents_seen.via END,
				key_id = CASE WHEN EXCLUDED.last_seen > agents_seen.last_seen AND EXCLUDED.key_id IS NOT NULL THEN EXCLUDED.key_id ELSE agents_seen.key_id END,
				tier = CASE WHEN `+fresh+` THEN EXCLUDED.tier ELSE agents_seen.tier END,
				tier_key = CASE WHEN `+fresh+` THEN EXCLUDED.tier_key ELSE agents_seen.tier_key END,
				last_seen = GREATEST(agents_seen.last_seen, EXCLUDED.last_seen)
			RETURNING (xmax = 0)`,
			repo, a.Name, a.Login, a.Via, a.FirstSeen.UTC(), a.LastSeen.UTC(), a.KeyID).Scan(&first)
		if err != nil || !first {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1, $2)`, agentsLock, repoLockKey(repo)); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM agents_seen WHERE repo = $1 AND name IN
			(SELECT name FROM agents_seen WHERE repo = $1
				ORDER BY (name = $3) DESC, (accepted_at IS NOT NULL) DESC, last_seen DESC, name OFFSET $2)`,
			repo, agents.MaxPerRepo, a.Name)
		return err
	})
	return first, err
}

// AgentsSeen implements agents.Store.
func (db *DB) AgentsSeen(ctx context.Context, repo string) ([]agents.Agent, error) {
	rows, err := db.pool.Query(ctx, `SELECT `+agentColumns+` FROM agents_seen WHERE repo = $1 ORDER BY last_seen DESC, name LIMIT $2`,
		strings.ToLower(repo), agents.MaxPerRepo)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []agents.Agent
	for rows.Next() {
		a, err := scanAgent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// AgentSeen implements agents.Store.
func (db *DB) AgentSeen(ctx context.Context, repo, name string) (agents.Agent, bool, error) {
	a, err := scanAgent(db.pool.QueryRow(ctx, `SELECT `+agentColumns+` FROM agents_seen WHERE repo = $1 AND name = $2`, strings.ToLower(repo), name))
	if errors.Is(err, pgx.ErrNoRows) {
		return agents.Agent{}, false, nil
	}
	if err != nil {
		return agents.Agent{}, false, err
	}
	return a, true, nil
}

// AcceptAgents implements agents.Store.
func (db *DB) AcceptAgents(ctx context.Context, repo, name, who string, at time.Time) (int, error) {
	tag, err := db.pool.Exec(ctx, `UPDATE agents_seen SET accepted_by = $3, accepted_at = $4
		WHERE repo = $1 AND ($2 = '' OR name = $2) AND accepted_at IS NULL`, strings.ToLower(repo), name, who, at.UTC())
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// ForgetAgent implements agents.Store.
func (db *DB) ForgetAgent(ctx context.Context, repo, name string) (bool, error) {
	tag, err := db.pool.Exec(ctx, `DELETE FROM agents_seen WHERE repo = $1 AND name = $2`, strings.ToLower(repo), name)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// NoteAgentLauncher records, on agent name's row in repo (already stable,
// as the agents seen keep it), the launcher that made start startID
// (#1335), and that start's ID (#1966), so the Agents page matches the run
// to this agent exactly (AgentStarts). A start or a name the database
// doesn't know changes nothing, so a made-up start ID can't name a
// launcher or a run. ok is true when the row now
// records that start's launcher, whether it changed or already did; false
// means the start or the name isn't known (yet: the agents seen may not
// have the name's row), so the caller may try again later.
func (db *DB) NoteAgentLauncher(ctx context.Context, repo, name, startID string) (bool, error) {
	tag, err := db.pool.Exec(ctx, `UPDATE agents_seen a SET launcher_id = s.launcher_id, start_id = s.id
		FROM launcher_starts s
		WHERE a.repo = lower($1) AND a.name = $2 AND lower(s.repo) = lower($1) AND s.id = $3`, repo, name, startID)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// AgentLaunchers is the launcher each agent seen in repo last came from
// (NoteAgentLauncher), by name: at most agents.MaxPerRepo.
func (db *DB) AgentLaunchers(ctx context.Context, repo string) (map[string]string, error) {
	rows, err := db.pool.Query(ctx, `SELECT name, launcher_id FROM agents_seen
		WHERE repo = $1 AND launcher_id IS NOT NULL ORDER BY last_seen DESC, name LIMIT $2`,
		strings.ToLower(repo), agents.MaxPerRepo)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var name, id string
		if err := rows.Scan(&name, &id); err != nil {
			return nil, err
		}
		out[name] = id
	}
	return out, rows.Err()
}

// AgentStarts is the start ID each agent seen in repo last called in with
// (NoteAgentLauncher), by name: at most agents.MaxPerRepo, the agents
// seen latest.
func (db *DB) AgentStarts(ctx context.Context, repo string) (map[string]string, error) {
	rows, err := db.pool.Query(ctx, `SELECT name, start_id FROM agents_seen
		WHERE repo = $1 AND start_id IS NOT NULL ORDER BY last_seen DESC, name LIMIT $2`,
		strings.ToLower(repo), agents.MaxPerRepo)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var name, id string
		if err := rows.Scan(&name, &id); err != nil {
			return nil, err
		}
		out[name] = id
	}
	return out, rows.Err()
}

// NoteKeyTier records tier, the task size access key keyID's wait served,
// with the key it was saved for, on every agent seen in repos whose latest
// calls used that key (#1585, #1619), so every server copy, and this one
// after a restart, shows it. A tier already recorded changes nothing.
// found is how many of repos have an agent using the key.
func (db *DB) NoteKeyTier(ctx context.Context, repos []string, keyID, tier string) (int, error) {
	if keyID == "" || tier == "" || len(repos) == 0 {
		return 0, nil
	}
	lower := make([]string, len(repos))
	for i, r := range repos {
		lower[i] = strings.ToLower(r)
	}
	// The update runs whether or not the count reads it; the count sees
	// the rows as they were, and the update changes neither repo nor
	// key_id.
	var found int
	err := db.pool.QueryRow(ctx, `WITH u AS (UPDATE agents_seen SET tier = $3, tier_key = $2
			WHERE repo = ANY($1) AND key_id = $2 AND (tier IS DISTINCT FROM $3 OR tier_key IS DISTINCT FROM $2))
		SELECT count(DISTINCT repo) FROM agents_seen WHERE repo = ANY($1) AND key_id = $2`,
		lower, keyID, tier).Scan(&found)
	return found, err
}

// AgentTiers is the task size each agent seen in repo last waited with
// (NoteKeyTier), by name: only a tier saved for the key the agent uses
// now. At most agents.MaxPerRepo.
func (db *DB) AgentTiers(ctx context.Context, repo string) (map[string]string, error) {
	rows, err := db.pool.Query(ctx, `SELECT name, tier FROM agents_seen
		WHERE repo = $1 AND tier IS NOT NULL AND tier_key = key_id ORDER BY last_seen DESC, name LIMIT $2`,
		strings.ToLower(repo), agents.MaxPerRepo)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var name, tier string
		if err := rows.Scan(&name, &tier); err != nil {
			return nil, err
		}
		out[name] = tier
	}
	return out, rows.Err()
}
