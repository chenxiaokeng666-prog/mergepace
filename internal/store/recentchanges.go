package store

import (
	"context"
	"fmt"
	"time"

	"github.com/mergepace/mergepace/internal/levels"
)

// MaxRecentChanges is the most changes RecentChanges returns.
const MaxRecentChanges = 50

// RecentChange is one saved change to a setting at a level: who made it,
// when, and the value before and after.
type RecentChange struct {
	Setting levels.Setting
	Version int64 // the version the change made
	By      Who
	At      time.Time
	Summary string
	// Before is the value before; nil when it was not set. After is the
	// value after (the next change's value before, or the value now); nil
	// when it is not set.
	Before, After any
}

// RecentChanges lists the newest changes at a level across its settings,
// newest first, at most limit (and MaxRecentChanges). It reads the history
// the store keeps (the last 20 changes per setting), and writes nothing.
func (db *DB) RecentChanges(ctx context.Context, level levels.Ref, limit int) ([]RecentChange, error) {
	if limit <= 0 || limit > MaxRecentChanges {
		limit = MaxRecentChanges
	}
	// An organization's rows are kept under its own ID (orgSettingsKey).
	key, err := orgSettingsKey(ctx, db.pool, level)
	if err != nil {
		return nil, err
	}
	rows, err := db.pool.Query(ctx, `SELECT h.setting, h.version, h.value_before, h.by_id, h.by_login, h.at, h.summary,
			nx.found, nx.value_before, cur.found, cur.value
		FROM level_settings_history h
		LEFT JOIN LATERAL (SELECT true AS found, n.value_before FROM level_settings_history n
			WHERE n.level_kind = h.level_kind AND n.level_key = h.level_key AND n.setting = h.setting AND n.version > h.version
			ORDER BY n.version LIMIT 1) nx ON true
		LEFT JOIN LATERAL (SELECT true AS found, l.value FROM level_settings l
			WHERE l.level_kind = h.level_kind AND l.level_key = h.level_key AND l.setting = h.setting) cur ON true
		WHERE h.level_kind = $1 AND h.level_key = $2
		ORDER BY h.at DESC, h.version DESC LIMIT $3`, string(level.Kind), key, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RecentChange
	for rows.Next() {
		var c RecentChange
		var name string
		var before, nextBefore, now []byte
		var hasNext, hasNow *bool
		if err := rows.Scan(&name, &c.Version, &before, &c.By.ID, &c.By.Login, &c.At, &c.Summary, &hasNext, &nextBefore, &hasNow, &now); err != nil {
			return nil, err
		}
		c.Setting = levels.Setting(name)
		d, ok := levels.Lookup(c.Setting)
		if !ok {
			continue // a setting this version doesn't know (as readLevel)
		}
		after := now
		if hasNext != nil && *hasNext {
			after = nextBefore
		}
		if before != nil {
			if c.Before, err = decodeValue(d, before); err != nil {
				return nil, fmt.Errorf("An earlier value of %s can't be read (%v).", name, err)
			}
		}
		if after != nil {
			if c.After, err = decodeValue(d, after); err != nil {
				return nil, fmt.Errorf("A value of %s can't be read (%v).", name, err)
			}
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
