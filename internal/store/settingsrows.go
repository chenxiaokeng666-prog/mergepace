package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mergepace/mergepace/internal/settings"
)

// Settings written when they change, one row at a time, and read by every
// server copy (#919). Each row has a version, raised by every write, so a
// write based on an older copy of the row is refused (PutSettings,
// DeleteSettings); repo_settings_version counts every change of any row,
// so a copy reads it every 10 seconds (SettingsChanges) and reads the rows
// again (LoadSettingsRows) only when it moved.

// SavedSettings is one repository's saved settings and the row's version.
type SavedSettings struct {
	Settings settings.Settings
	Version  int64
	// Unreadable: a row is saved but this copy can't read it (bad JSON,
	// a field this version doesn't know, two IDs, or a value its settings.Settings.Validate refuses, e.g.
	// saved by a newer version during a rolling deploy). It is not "no
	// settings": fail closed, so callers keep what memory has and never
	// write over it.
	Unreadable bool
}

// SettingsChanges reads the counter of changes to any repository's
// settings.
func (db *DB) SettingsChanges(ctx context.Context) (int64, error) {
	var v int64
	err := db.pool.QueryRow(ctx, `SELECT version FROM repo_settings_version`).Scan(&v)
	return v, err
}

// bumpSettingsChanges raises the counter of changes, in tx.
func bumpSettingsChanges(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `UPDATE repo_settings_version SET version = version + 1`)
	return err
}

// LoadSettingsRows returns every repository's saved settings with their
// rows' versions, keyed by lower-case name, the counter of changes read
// before them (so the rows are never older than it), and the names of rows
// it couldn't read (left out, as LoadSettings does).
func (db *DB) LoadSettingsRows(ctx context.Context) (rows map[string]SavedSettings, changes int64, bad []string, err error) {
	err = pgx.BeginTxFunc(ctx, db.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT version FROM repo_settings_version`).Scan(&changes); err != nil {
			return err
		}
		r, err := tx.Query(ctx, `SELECT repo, settings, host, repo_id, version FROM repo_settings ORDER BY repo`)
		if err != nil {
			return err
		}
		defer r.Close()
		rows, bad = map[string]SavedSettings{}, nil
		for r.Next() {
			var repo, host, id string
			var b []byte
			var v int64
			if err := r.Scan(&repo, &b, &host, &id, &v); err != nil {
				return err
			}
			st, ok := readSettingsRow(repo, b, host, id)
			if !ok {
				bad = append(bad, repo)
				continue
			}
			rows[strings.ToLower(repo)] = SavedSettings{Settings: st, Version: v}
		}
		return r.Err()
	})
	return rows, changes, bad, err
}

// readSettingsRow reads one repo_settings row: LoadSettings,
// LoadSettingsRows and SettingsRow all read rows with it. It applies the
// columns' code host and ID when the settings have none, and gone
// (settings.RepoIDGone) when the columns say so (PutSettings before it
// wrote the copy inside the settings too); false for a row that can't be
// read, has two IDs or doesn't pass Validate. A field this version doesn't
// know (a row saved by a newer version) makes the row unreadable: read
// as readable, this copy's next write would drop that field (fail
// closed).
func readSettingsRow(repo string, b []byte, host, id string) (settings.Settings, bool) {
	var st settings.Settings
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&st); err != nil || dec.More() || !strings.EqualFold(st.Repo, repo) {
		return st, false
	}
	switch {
	case st.RepoID == "":
		st.Host, st.RepoID = host, id
	case id == settings.RepoIDGone && st.Host == host:
		st.RepoID = id
	case id != "" && (st.Host != host || st.RepoID != id):
		return st, false
	}
	if st.Clean().Validate() != nil {
		return st, false
	}
	return st, true
}

// SettingsRow reads repo's saved settings and its row's version; ok is
// false when nothing is saved, or when a row is saved that this copy
// can't read: then Unreadable is set, with the row's version, and the
// caller must not treat it as none (fail closed).
func (db *DB) SettingsRow(ctx context.Context, repo string) (SavedSettings, bool, error) {
	var name, host, id string
	var b []byte
	var v int64
	err := db.pool.QueryRow(ctx, `SELECT repo, settings, host, repo_id, version FROM repo_settings WHERE repo = lower($1)`, repo).Scan(&name, &b, &host, &id, &v)
	if errors.Is(err, pgx.ErrNoRows) {
		return SavedSettings{}, false, nil
	}
	if err != nil {
		return SavedSettings{}, false, err
	}
	st, ok := readSettingsRow(name, b, host, id)
	if !ok {
		return SavedSettings{Version: v, Unreadable: true}, false, nil
	}
	return SavedSettings{Settings: st, Version: v}, true, nil
}

// ErrSettingsChanged: the row changed since the version a write was based
// on (another server copy saved it meanwhile), so nothing was written.
var ErrSettingsChanged = errors.New("these settings were changed meanwhile")

// PutSettings writes st as its repository's row, in one transaction, if
// the row is still at version base (base 0: no row yet), and returns the
// row's new version. Otherwise it writes nothing and returns
// ErrSettingsChanged. Settings without a repository ID keep the ID the row
// has (FillRepoIDs and RenameRepo write the database only). Another row
// holding st's ID (the repository's settings under an older name) is
// marked gone (settings.RepoIDGone), as SaveSettings does: one repository
// has one row, the one saved last.
func (db *DB) PutSettings(ctx context.Context, st settings.Settings, base int64) (int64, error) {
	b, err := json.Marshal(st)
	if err != nil {
		return 0, err
	}
	k := strings.ToLower(st.Repo)
	var v int64
	err = pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		if st.RepoID != "" && st.RepoID != settings.RepoIDGone {
			// The copy inside the settings too, so the row reads as gone
			// (readSettingsRow), not as unreadable with two IDs.
			if _, err := tx.Exec(ctx, `UPDATE repo_settings SET repo_id = $3, version = version + 1,
					settings = settings || jsonb_build_object('repo_id', $3::text)
				WHERE host = $1 AND repo_id = $2 AND repo <> $4`, st.Host, st.RepoID, settings.RepoIDGone, k); err != nil {
				return err
			}
		}
		var r pgx.Row
		if base == 0 {
			r = tx.QueryRow(ctx, `INSERT INTO repo_settings (repo, settings, updated_at, host, repo_id, version) VALUES ($1,$2,$3,$4,$5,1)
				ON CONFLICT (repo) DO NOTHING RETURNING version`, k, b, st.UpdatedAt, st.Host, st.RepoID)
		} else {
			r = tx.QueryRow(ctx, `UPDATE repo_settings SET settings = $2, updated_at = $3,
					host = CASE WHEN $5 = '' THEN host ELSE $4 END, repo_id = CASE WHEN $5 = '' THEN repo_id ELSE $5 END,
					version = version + 1
				WHERE repo = $1 AND version = $6 RETURNING version`, k, b, st.UpdatedAt, st.Host, st.RepoID, base)
		}
		if err := r.Scan(&v); errors.Is(err, pgx.ErrNoRows) {
			return ErrSettingsChanged
		} else if err != nil {
			return err
		}
		return bumpSettingsChanges(ctx, tx)
	})
	return v, err
}

// PatchSettingsSafety writes sf (settings.Safety.Patch: only ever the
// stricter way) onto repo's saved row, which this copy can't read as a
// whole, keeping every other key of it as it is, so a pause confirmed on
// this copy reaches every copy (#919). It reports whether the row
// changed (its version and the counter of changes then move); nothing is
// written when the row already holds it all, or when there is no row
// (the change is then written as a whole: ErrSettingsChanged).
func (db *DB) PatchSettingsSafety(ctx context.Context, repo string, sf settings.Safety) (bool, error) {
	if sf.Empty() {
		return false, nil
	}
	changed := false
	err := pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		var b []byte
		err := tx.QueryRow(ctx, `SELECT settings FROM repo_settings WHERE repo = lower($1) FOR UPDATE`, repo).Scan(&b)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrSettingsChanged
		}
		if err != nil {
			return err
		}
		out, ch, err := sf.Patch(b, time.Now())
		if err != nil || !ch {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE repo_settings SET settings = $2, version = version + 1 WHERE repo = lower($1)`, repo, out); err != nil {
			return err
		}
		changed = true
		return bumpSettingsChanges(ctx, tx)
	})
	return changed, err
}

// DeleteSettings deletes repo's row if it is still at version base, so the
// defaults apply again; otherwise it deletes nothing and returns
// ErrSettingsChanged. base 0 (no row was read) deletes nothing unless a row
// was saved meanwhile: then ErrSettingsChanged too.
func (db *DB) DeleteSettings(ctx context.Context, repo string, base int64) error {
	return pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		if base == 0 {
			var there bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM repo_settings WHERE repo = lower($1))`, repo).Scan(&there); err != nil {
				return err
			}
			if there {
				return ErrSettingsChanged
			}
			return nil
		}
		tag, err := tx.Exec(ctx, `DELETE FROM repo_settings WHERE repo = lower($1) AND version = $2`, repo, base)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrSettingsChanged
		}
		return bumpSettingsChanges(ctx, tx)
	})
}
