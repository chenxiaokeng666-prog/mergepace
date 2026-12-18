package store

// Per-organization sealing keys (#983; access design, "Secrets"): the
// organizations' keys, wrapped (secret.OrgKeys), re-wrapping them all when
// the server key is rotated, and moving the organizations' secrets still
// sealed with the server key onto their organization's key. Migration
// 0078_org_keys.sql says what each column holds.

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/mergepace/mergepace/internal/integration/secret"
)

var _ secret.OrgKeys = (*DB)(nil)

// orgSealKeysLock is the advisory lock of the organizations' keys:
// re-wrapping takes it alone, so two copies never re-wrap at once, and
// adding a key shares it, so no key is added while they are re-wrapped.
// It doesn't stop a copy still on the old server key (during a rolling
// deploy) from adding a key wrapped with it after a re-wrap: the re-wrap
// leaves keys already on the new server key as they are, so running it
// again once every copy has the new key re-wraps those.
var orgSealKeysLock = LoopLockKey("organization keys")

// movedKeyPrefix starts the org of a key whose organization's data was
// deleted while a repository that moved to another organization still had
// secrets sealed with it (orgKeysStage): no login starts with "-" or
// has ":", so it is no organization's key any more, and nothing is sealed
// with it; it only opens those secrets until they are re-sealed with
// their new organization's key, and then it goes (dropUnusedMovedKeys).
const movedKeyPrefix = "-moved:"

// orgKeyLock is the advisory lock of one organization's key ($1, its login
// in lower case): adding the organization's key shares it, the deletion of
// its data takes it alone at its keys' stage, and moving a repository out
// of it (RenameRepo) shares it, so neither lands in the middle of that
// stage.
const orgKeyLock = `hashtextextended('org_keys:' || $1::text, 0)`

// orgIDKeyLock is the advisory lock of one organization's keys ($1, its
// ID as text): adding a key for one of its code accounts takes it alone,
// so two of them don't each add one at once, and deleting the
// organization takes it alone, so no key of it is added meanwhile.
const orgIDKeyLock = `hashtextextended('org_keys:id:' || $1::text, 0)`

// orgKeyOf finds the key of the organization code account $1 (its login
// in lower case) is linked to: any of that organization's keys, the same
// one for each of its code accounts (the one with the lowest ID, as a
// code account linked with a key of its own brings one), so its secrets
// are all sealed with one key (docs/design/orgs, "On a shared server").
// A code account linked to none has a key of its own, by its login.
const orgKeyOf = `WITH o AS (SELECT org_id_of_login($1) AS id)
	SELECT k.id, k.wrapped FROM org_keys k, o
	WHERE CASE WHEN o.id IS NULL THEN k.org = $1 ELSE k.org_id = o.id END
	ORDER BY k.id LIMIT 1`

// usesKey is the condition that some secret of a repository of none of
// the code accounts $1 (their logins in lower case, a text[]; {""} for
// none) is sealed with key k (org_keys k): a
// launcher's, a repository connection's or a task webhook's (byte 2, then
// the key's ID, secret.Sealer.SealOrg; a task webhook's row ID is its
// repository in lower case).
const usesKey = `(EXISTS (SELECT 1 FROM launchers l JOIN connections lc ON lc.launcher_id = l.id
		WHERE substring(lc.sealed_secret from 1 for 1) = '\x02'::bytea
		AND encode(substring(lc.sealed_secret from 2 for 16), 'hex') = k.id AND lower(split_part(l.repo, '/', 1)) <> ALL($1::text[]))
	OR EXISTS (SELECT 1 FROM connections c WHERE c.level = 'repo' AND substring(c.sealed_secret from 1 for 1) = '\x02'::bytea
		AND encode(substring(c.sealed_secret from 2 for 16), 'hex') = k.id AND lower(split_part(c.repo, '/', 1)) <> ALL($1::text[]))
	OR EXISTS (SELECT 1 FROM task_hook_secrets t WHERE substring(t.secret from 1 for 1) = '\x02'::bytea
		AND encode(substring(t.secret from 2 for 16), 'hex') = k.id AND lower(split_part(t.id, '/', 1)) <> ALL($1::text[])))`

// orgKeysStage is what the deletion of org's data ($1) does before it
// deletes org's key, at its keys' stage, in the batch's transaction:
// it takes org's key lock alone (so no key is added for org and no
// repository moves out of it meanwhile), keeps org's key, detached from
// org, while a repository that moved to another organization still has
// secrets sealed with it (until the re-seal moves them onto their new
// organization's key: deleting org's data mustn't destroy another
// organization's secrets), and deletes the detached keys no other
// organization's secret uses any more (org's own secrets go with its
// data).
func orgKeysStage(ctx context.Context, tx pgx.Tx, d OrgDelete) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(`+orgKeyLock+`)`, d.Org); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE org_keys k SET org = $2::text || k.id, org_id = NULL WHERE k.org = lower($3) AND `+usesKey,
		[]string{strings.ToLower(d.Org)}, movedKeyPrefix, d.Org); err != nil {
		return err
	}
	return dropUnusedMovedKeys(ctx, tx, d.Org, "")
}

// dropUnusedMovedKeys deletes the detached keys (movedKeyPrefix) no secret
// of a repository outside organization org ("" for none) is sealed with
// any more, or only key id when set.
func dropUnusedMovedKeys(ctx context.Context, q interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}, org, id string) error {
	_, err := q.Exec(ctx, `DELETE FROM org_keys k WHERE starts_with(k.org, $2) AND ($3 = '' OR k.id = $3) AND NOT `+usesKey,
		[]string{strings.ToLower(org)}, movedKeyPrefix, id)
	return err
}

// deleteOrgKeys deletes the keys of organization id (its ID; docs/design/orgs,
// "On a shared server": sealing keys are per organization, and deleting
// it deletes its key first), in the deletion's transaction, before
// anything else of it goes: from then on none of its secrets opens, on
// this copy at once and on the others once their kept copy of the key
// expires (secret.OrgKeyCacheTime). logins are its code accounts' logins
// in lower case. A key that a secret of a repository outside those code
// accounts is still sealed with (a repository that moved away, not
// re-sealed yet) is kept, detached as orgKeysStage keeps one, so
// deleting this organization never destroys another's secrets; the
// re-seal moves them and then it goes (dropUnusedMovedKeys). It takes
// each code account's key lock alone (orgKeyLock, in one order), so no
// key is added for them while it runs, and returns how many keys it
// deleted.
func deleteOrgKeys(ctx context.Context, tx pgx.Tx, id string, logins []string) (int64, error) {
	logins = slices.Clone(logins)
	for i, l := range logins {
		logins[i] = strings.ToLower(l)
	}
	slices.Sort(logins)
	logins = slices.Compact(logins)
	for _, l := range logins {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(`+orgKeyLock+`)`, l); err != nil {
			return 0, err
		}
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(`+orgIDKeyLock+`)`, id); err != nil {
		return 0, err
	}
	if logins == nil {
		logins = []string{""}
	}
	if _, err := tx.Exec(ctx, `UPDATE org_keys k SET org = $2::text || k.id, org_id = NULL WHERE k.org_id::text = $3 AND `+usesKey,
		logins, movedKeyPrefix, id); err != nil {
		return 0, err
	}
	tag, err := tx.Exec(ctx, `DELETE FROM org_keys WHERE org_id::text = $1`, id)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// DropUnusedMovedKeys deletes every detached key (a deleted
// organization's, kept for a repository that moved out of it) no secret is
// sealed with any more: the re-seal runs it each time, so such a key goes
// even when the secrets that used it were deleted rather than re-sealed
// (a launcher or connection removed before the re-seal moved it).
func (db *DB) DropUnusedMovedKeys(ctx context.Context) error {
	return dropUnusedMovedKeys(ctx, db.pool, "", "")
}

// OrgKey returns org's key (secret.OrgKeys): its ID and the key wrapped.
// org is a code account's login: its key is the key of the organization
// it is linked to (orgKeyOf).
func (db *DB) OrgKey(ctx context.Context, org string) (string, []byte, bool, error) {
	if strings.HasPrefix(org, "-") {
		return "", nil, false, nil // no login: a detached key isn't one's
	}
	var id string
	var wrapped []byte
	err := db.pool.QueryRow(ctx, orgKeyOf, strings.ToLower(org)).Scan(&id, &wrapped)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, false, nil
	}
	return id, wrapped, err == nil, err
}

// OrgKeyByID returns the wrapped key with ID id (secret.OrgKeys).
func (db *DB) OrgKeyByID(ctx context.Context, id string) ([]byte, bool, error) {
	var wrapped []byte
	err := db.pool.QueryRow(ctx, `SELECT wrapped FROM org_keys WHERE id = $1`, id).Scan(&wrapped)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	return wrapped, err == nil, err
}

// AddOrgKey keeps org's new key unless org has one already, and returns
// the one org has now (secret.OrgKeys). It waits while the keys are
// re-wrapped (RewrapOrgKeys), and while the deletion of org's data is at
// its keys' stage; once that deletion has started and until it has
// finished it adds nothing and returns secret.ErrOrgDeleting, so no key
// made meanwhile outlives it.
func (db *DB) AddOrgKey(ctx context.Context, org, id string, wrapped []byte) (string, []byte, error) {
	org = strings.ToLower(org)
	if org == "" || id == "" || len(wrapped) == 0 || strings.HasPrefix(org, "-") {
		return "", nil, errors.New("an organization key needs its organization, ID and wrapped key")
	}
	var gotID string
	var got []byte
	err := pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared($1)`, orgSealKeysLock); err != nil {
			return err
		}
		// Then org's own lock, so the deletion's keys' stage (which takes
		// it alone) is either over, and the deletion seen as started
		// below, or waits for this key and deletes it.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(`+orgKeyLock+`)`, org); err != nil {
			return err
		}
		var deleting bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM org_deletes WHERE org = $1 AND started IS NOT NULL AND finished IS NULL)`, org).Scan(&deleting); err != nil {
			return err
		}
		if deleting {
			return secret.ErrOrgDeleting
		}
		// Linked to an organization: its key is the organization's, so
		// the organization's lock comes last, alone (two of its code
		// accounts add none at once), and a key it has already wins.
		var orgID *string
		if err := tx.QueryRow(ctx, `SELECT org_id_of_login($1)::text`, org).Scan(&orgID); err != nil {
			return err
		}
		if orgID != nil {
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(`+orgIDKeyLock+`)`, *orgID); err != nil {
				return err
			}
			err := tx.QueryRow(ctx, orgKeyOf, org).Scan(&gotID, &got)
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO org_keys (id, org, wrapped) VALUES ($1, $2, $3) ON CONFLICT (org) DO NOTHING`, id, org, wrapped); err != nil {
			return err
		}
		// Read in the same transaction: the one org has now, this one or
		// the one another copy added first (the insert above waited for it).
		return tx.QueryRow(ctx, orgKeyOf, org).Scan(&gotID, &got)
	})
	if err != nil {
		return "", nil, err
	}
	return gotID, got, nil
}

// orgKeysPage is how many keys RewrapOrgKeys reads at a time.
const orgKeysPage = 500

// RewrapOrgKeys re-wraps every organization's key with rewrap (from the
// old server key to the new one, secret.Sealer.RewrapKey), in one
// transaction under the keys' advisory lock, so two copies never re-wrap
// at once and a key either is re-wrapped with all the others or not at
// all: one that rewrap refuses stops it, and nothing changes. A key for
// which rewrap returns nil (already on the new server key) is left as it
// is, so it can be run again until none is left on the old one. It
// returns how many were re-wrapped. The secrets sealed with the keys stay
// as they are.
func (db *DB) RewrapOrgKeys(ctx context.Context, now time.Time, rewrap func(id string, wrapped []byte) ([]byte, error)) (int, error) {
	n := 0
	err := pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		n = 0
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, orgSealKeysLock); err != nil {
			return err
		}
		after := ""
		for {
			rows, err := tx.Query(ctx, `SELECT id, wrapped FROM org_keys WHERE id > $1 ORDER BY id LIMIT $2 FOR UPDATE`, after, orgKeysPage)
			if err != nil {
				return err
			}
			type key struct {
				id      string
				wrapped []byte
			}
			page, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (key, error) {
				var k key
				return k, r.Scan(&k.id, &k.wrapped)
			})
			if err != nil {
				return err
			}
			for _, k := range page {
				w, err := rewrap(k.id, k.wrapped)
				if err != nil {
					return fmt.Errorf("re-wrapping organization key %s: %w", k.id, err)
				}
				if w == nil {
					continue // already on the new server key
				}
				if _, err := tx.Exec(ctx, `UPDATE org_keys SET wrapped = $2, rewrapped = $3 WHERE id = $1`, k.id, w, now); err != nil {
					return err
				}
				n++
			}
			if len(page) < orgKeysPage {
				return nil
			}
			after = page[len(page)-1].id
		}
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

// The tables holding organizations' secrets still sealed with the server
// key: launchers (a repository's, or one at an organization or a
// project), repositories' connections and task webhooks.
// Connections at the server level belong to the server, and the
// organization and project levels have none yet.
const (
	ServerSealedLaunchers   = "launchers"
	ServerSealedConnections = "connections"
	ServerSealedTaskHooks   = "task_hook_secrets"
)

// ServerSealedTables lists every table of ServerSealedOrgSecrets, in the
// order the re-seal reads them.
var ServerSealedTables = []string{ServerSealedLaunchers, ServerSealedConnections, ServerSealedTaskHooks}

// ServerSealed is one organization's secret sealed with the server key,
// or with another organization's key (its repository moved).
type ServerSealed struct {
	// Table is one of ServerSealedTables; ID the
	// record's ID, the secret is bound to.
	Table, ID string
	// Org is the organization's login in lower case.
	Org    string
	Sealed []byte
}

// SealID is the ID the secret is sealed for (secret.Sealer.Seal's id):
// the record's ID, but TaskHookSealID of the repository for a task
// webhook's.
func (s ServerSealed) SealID() string {
	if s.Table == ServerSealedTaskHooks {
		return TaskHookSealID(s.ID)
	}
	return s.ID
}

// serverSealedQuery is each table's query of ServerSealedOrgSecrets: $1
// the ID after which to read, $2 the most to read. A secret sealed with
// the server key starts with byte 1 (secret.Sealer.Seal); one sealed with
// an organization's key starts with byte 2 and that key's ID
// (secret.Sealer.SealOrg), so one sealed with another organization's key
// than its repository's owner now (the repository moved to another
// organization, RenameRepo) is listed too.
var serverSealedQuery = map[string]string{
	// A launcher at an organization or a project (#220) keeps its
	// organization's login as repo (no '/', launcher.checkLevel), so
	// split_part gives that login as it gives a repository's owner.
	// Its secret is its connection's (#3590), found by launcher_id; the
	// organization is still the launcher's.
	ServerSealedLaunchers: `SELECT l.id, lower(split_part(l.repo, '/', 1)), lc.sealed_secret FROM launchers l
		JOIN connections lc ON lc.launcher_id = l.id
		WHERE l.id > $1 AND (l.repo LIKE '%/%' OR (l.level_kind <> 'repo' AND l.repo <> ''))
		AND ` + notOnOwnKey("lc.sealed_secret", "l.repo") + ` ORDER BY l.id LIMIT $2`,
	ServerSealedConnections: `SELECT id, lower(split_part(repo, '/', 1)), sealed_secret FROM connections
		WHERE id > $1 AND level = 'repo' AND repo LIKE '%/%' AND ` + notOnOwnKey("sealed_secret", "repo") + ` ORDER BY id LIMIT $2`,
	// A task webhook's row ID is its repository in lower case (t.id:
	// org_keys has an id too).
	ServerSealedTaskHooks: `SELECT t.id, lower(split_part(t.id, '/', 1)), t.secret FROM task_hook_secrets t
		WHERE t.id > $1 AND t.id LIKE '%/%' AND ` + notOnOwnKey("t.secret", "t.id") + ` ORDER BY t.id LIMIT $2`,
}

// notOnOwnKey is the condition that column holds a secret sealed with the
// server key, or with another key than the organization's of the
// repository in column repo. Both are compared inside a query of org_keys
// k, so a name k has too (id) must be qualified.
func notOnOwnKey(column, repo string) string {
	return `(substring(` + column + ` from 1 for 1) = '\x01'::bytea
		OR (substring(` + column + ` from 1 for 1) = '\x02'::bytea AND NOT EXISTS (SELECT 1 FROM org_keys k
			WHERE k.id = encode(substring(` + column + ` from 2 for 16), 'hex')
			AND (k.org = lower(split_part(` + repo + `, '/', 1))
				OR k.org_id = org_id_of_login(lower(split_part(` + repo + `, '/', 1)))))))`
}

// serverSealedUpdate is each table's update of ResealOrgSecret.
var serverSealedUpdate = map[string]string{
	ServerSealedLaunchers:   `UPDATE connections SET sealed_secret = $3 WHERE launcher_id = $1 AND sealed_secret = $2`,
	ServerSealedConnections: `UPDATE connections SET sealed_secret = $3 WHERE id = $1 AND sealed_secret = $2`,
	ServerSealedTaskHooks:   `UPDATE task_hook_secrets SET secret = $3 WHERE id = $1 AND secret = $2`,
}

// ServerSealedOrgSecrets returns at most limit of table's organizations'
// secrets still sealed with the server key, or with another
// organization's key than the one the repository belongs to now, by ID
// after after.
func (db *DB) ServerSealedOrgSecrets(ctx context.Context, table, after string, limit int) ([]ServerSealed, error) {
	q, ok := serverSealedQuery[table]
	if !ok {
		return nil, fmt.Errorf("no organization secrets in table %q", table)
	}
	rows, err := db.pool.Query(ctx, q, after, min(max(limit, 1), 1000))
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (ServerSealed, error) {
		s := ServerSealed{Table: table}
		return s, r.Scan(&s.ID, &s.Org, &s.Sealed)
	})
}

// ResealOrgSecret replaces s's secret with sealed (the same secret sealed
// with its organization's key), only if the record still has s.Sealed: a
// secret changed meanwhile is left as it is. It reports whether it was
// replaced.
func (db *DB) ResealOrgSecret(ctx context.Context, s ServerSealed, sealed []byte) (bool, error) {
	q, ok := serverSealedUpdate[s.Table]
	if !ok {
		return false, fmt.Errorf("no organization secrets in table %q", s.Table)
	}
	if err := secret.CheckSealed(sealed); err != nil {
		return false, err
	}
	tag, err := db.pool.Exec(ctx, q, s.ID, s.Sealed, sealed)
	if err != nil || tag.RowsAffected() == 0 {
		return false, err
	}
	// The secret was on a key detached from its deleted organization (a
	// moved repository's): that key goes once nothing uses it any more.
	if len(s.Sealed) > 1+secret.KeyIDSize && s.Sealed[0] == 2 {
		if err := dropUnusedMovedKeys(ctx, db.pool, "", hex.EncodeToString(s.Sealed[1:1+secret.KeyIDSize])); err != nil {
			return true, fmt.Errorf("re-sealed, but deleting the key it no longer needs failed: %w", err)
		}
	}
	return true, nil
}
