package store

// Invite links (#4362, part 4b of #981; docs/design/access/README.md,
// "Invite links" and "Data"): one role at one organization or project,
// given to the first signed-in person who accepts the link. Migration
// 0140_invites.sql says what each column holds. A link is a credential:
// its token is returned once, by MakeInvite, and only its hash is kept.
// This file keeps them, and each one made, withdrawn or accepted adds its
// audit entry in the same transaction. The access check and the People
// API (part 4d) decide who may make or withdraw one (only an Owner makes
// an Admin link) and, once organizations have their own sign-in, require
// it when accepting.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/fnv"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mergepace/mergepace/internal/levels"
)

// MaxOpenInvites is the most open (unused, not withdrawn, not expired)
// invites one level has.
const MaxOpenInvites = 20

// InviteLifetime is how long an invite works after it is made.
const InviteLifetime = 7 * 24 * time.Hour

// inviteKeep is how long a level keeps an invite after it was used,
// withdrawn or expired (the audit keeps the history), so a level's rows
// stay bounded.
const inviteKeep = 30 * 24 * time.Hour

// inviteTokenBytes is how many random bytes an invite's token has: 256
// bits, above the design's 128.
const inviteTokenBytes = 32

// inviteTokenPrefix starts every invite token, so one is easy to tell
// from other secrets.
const inviteTokenPrefix = "mpi_"

// maxInviteToken caps the token AcceptInvite hashes, in bytes.
const maxInviteToken = 200

// Why an invite can't be made or accepted, in plain words. None of them
// carries the token.
var (
	ErrInvitesFull       = fmt.Errorf("There are already %d open invite links here, the most there can be. Withdraw one first.", MaxOpenInvites)
	ErrInviteUnknown     = errors.New("This invite link isn't one Mergepace knows. Check you copied all of it, or ask for a new one.")
	ErrInviteUsed        = errors.New("This invite link was already used. Ask whoever sent it for a new one.")
	ErrInviteWithdrawn   = errors.New("This invite link was withdrawn. Ask whoever sent it for a new one.")
	ErrInviteExpired     = errors.New("This invite link has expired: links work for 7 days. Ask whoever sent it for a new one.")
	ErrInviteHigherRole  = errors.New("You already have a higher role here, so this invite link would change nothing. It stays open for someone else.")
	ErrInviteMakerGone   = errors.New("Your account was deleted, so no invite link was made. Sign in again to make one.")
	errInviteOwner       = errors.New("An invite link can't give Owner. Give Owner to a named login or group instead.")
	errInviteRoleUnknown = errors.New("An invite link gives viewer, member or admin. Pick one.")
)

// Invite is one invite's row, without its token or the token's hash.
type Invite struct {
	ID      int64
	Level   levels.Kind // levels.Org or levels.Project
	LevelID string
	// Role is GrantViewer, GrantMember or GrantAdmin.
	Role string
	// By made it at Created; it stops working at Expires.
	By      Who
	Created time.Time
	Expires time.Time
	// UsedBy is the account ID that accepted it at UsedAt; empty while
	// unused, and once that account is deleted (UsedAt stays: it is still
	// used).
	UsedBy string
	UsedAt time.Time
	// WithdrawnAt is when it was withdrawn; zero while not.
	WithdrawnAt time.Time
	// LevelName is the organization's login or the project's name, as the
	// audit names the level; set only by AcceptInvite ("" when not kept).
	LevelName string
}

// InviteAccept is who accepts an invite, and when: their account and the
// code host account they are signed in with (its stable ID, as a grant
// needs, and its login, for the audit).
type InviteAccept struct {
	Account        int64
	CodeHost       string
	CodeHostUserID string
	Login          string
	At             time.Time
}

// auditInvite adds the audit entry what for inv, by who, in tx.
func auditInvite(ctx context.Context, tx pgx.Tx, who Who, inv Invite, what, summary string) (levels.Ref, error) {
	ref, err := grantLevelRef(ctx, tx, inv.Level, inv.LevelID)
	if err != nil {
		return levels.Ref{}, err
	}
	return ref, addAudit(ctx, tx, who, ref, what, summary)
}

// checkInviteRole refuses a role an invite can't give: Owner, or one that
// isn't a role (fail closed).
func checkInviteRole(role string) error {
	switch role {
	case GrantViewer, GrantMember, GrantAdmin:
		return nil
	case GrantOwner:
		return errInviteOwner
	}
	return errInviteRoleUnknown
}

// inviteTokenHash is what is stored for token: its SHA-256, in lowercase
// hex.
func inviteTokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// newInviteToken makes a token: inviteTokenPrefix and inviteTokenBytes
// random bytes from crypto/rand, base64url without padding.
func newInviteToken() string {
	b := make([]byte, inviteTokenBytes)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand doesn't fail on supported systems
	}
	return inviteTokenPrefix + base64.RawURLEncoding.EncodeToString(b)
}

func invitesLockKey(level levels.Kind, levelID string) int64 {
	h := fnv.New64a()
	h.Write([]byte("mergepace invites " + string(level) + " " + levelID))
	return int64(h.Sum64())
}

const inviteCols = `id, level, level_id, role, by, by_login, created, expires, used_by, used_at, withdrawn_at`

func scanInvite(row pgx.Row) (Invite, error) {
	var inv Invite
	var level string
	var usedBy *string
	var usedAt, withdrawnAt *time.Time
	err := row.Scan(&inv.ID, &level, &inv.LevelID, &inv.Role, &inv.By.ID, &inv.By.Login,
		&inv.Created, &inv.Expires, &usedBy, &usedAt, &withdrawnAt)
	inv.Level = levels.Kind(level)
	if usedBy != nil {
		inv.UsedBy = *usedBy
	}
	if usedAt != nil {
		inv.UsedAt = *usedAt
	}
	if withdrawnAt != nil {
		inv.WithdrawnAt = *withdrawnAt
	}
	return inv, err
}

// MakeInvite makes an invite giving role at the level, by who at now, and
// returns it with its token: the only time the token is returned (only
// its hash is stored). It expires InviteLifetime after now. role is
// viewer, member or admin, never owner; the level is refused
// ErrInvitesFull when it already has MaxOpenInvites open invites, and
// ErrInviteMakerGone when by's account is gone (deleted, or never
// signed in). The
// level's invites that ended more than 30 days ago are removed. It is in
// the audit log, written in the same transaction.
func (db *DB) MakeInvite(ctx context.Context, level levels.Kind, levelID, role string, by Who, now time.Time) (Invite, string, error) {
	if err := checkGrantLevel(level, levelID); err != nil {
		return Invite{}, "", err
	}
	if err := checkInviteRole(role); err != nil {
		return Invite{}, "", err
	}
	if err := by.check(); err != nil {
		return Invite{}, "", err
	}
	if by.ID == "" {
		return Invite{}, "", errors.New("An invite link is made by a signed-in person. Sign in again.")
	}
	if len(by.ID) > maxGrantField || len(by.Login) > maxGrantField {
		return Invite{}, "", fmt.Errorf("Who made an invite link is at most %d characters.", maxGrantField)
	}
	if now.IsZero() {
		return Invite{}, "", errors.New("An invite link needs when it was made.")
	}
	now = now.UTC()
	token := newInviteToken()
	var inv Invite
	err := pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		// The maker's account first (#4772), before any other lock:
		// DeleteAccount locks the same rows before it withdraws their open
		// links, so one made while it runs is either refused here or
		// committed before it looks, and withdrawn by it.
		if err := lockInviteMaker(ctx, tx, by); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", invitesLockKey(level, levelID)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM invites WHERE level = $1 AND level_id = $2
			AND (used_at < $3 OR withdrawn_at < $3 OR expires < $3)`,
			string(level), levelID, now.Add(-inviteKeep)); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM invites WHERE level = $1 AND level_id = $2
			AND used_at IS NULL AND withdrawn_at IS NULL AND expires > $3`,
			string(level), levelID, now).Scan(&n); err != nil {
			return err
		}
		if n >= MaxOpenInvites {
			return ErrInvitesFull
		}
		var err error
		inv, err = scanInvite(tx.QueryRow(ctx, `INSERT INTO invites (level, level_id, role, token_hash, by, by_login, created, expires)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING `+inviteCols,
			string(level), levelID, role, inviteTokenHash(token), by.ID, by.Login, now, now.Add(InviteLifetime)))
		if err != nil {
			return err
		}
		_, err = auditInvite(ctx, tx, by, inv, "invite made",
			fmt.Sprintf("Made an invite link for the %s role, open for 7 days.", roleTitle(inv.Role)))
		return err
	})
	if err != nil {
		return Invite{}, "", err
	}
	return inv, token, nil
}

// accountIdentities selects, for a lock, the sign-in methods of the account
// whose code host account ID is $1 (as text: invites.by, Who.ID), the
// rows DeleteAccount deletes with the account.
const accountIdentities = `SELECT id FROM identities WHERE provider_config = 'github' AND subject = $1`

// lockInviteMaker locks, in tx and until it ends, the sign-in methods of
// by's account so DeleteAccount can't delete it meanwhile, and refuses
// with ErrInviteMakerGone when there are none: the account was deleted
// after the request was signed in (#4772), or was never one (fail
// closed).
func lockInviteMaker(ctx context.Context, tx pgx.Tx, by Who) error {
	tag, err := tx.Exec(ctx, accountIdentities+` FOR SHARE`, by.ID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrInviteMakerGone
	}
	return nil
}

// WithdrawInvite withdraws the level's invite id at now, so it can't be
// accepted. ok is false when the level has no such open invite (it was
// used, withdrawn, has expired, is another level's, or never was), with
// nothing changed. by is who withdraws it; it is in the audit log,
// written in the same transaction.
func (db *DB) WithdrawInvite(ctx context.Context, level levels.Kind, levelID string, id int64, by Who, now time.Time) (Invite, bool, error) {
	if err := checkGrantLevel(level, levelID); err != nil {
		return Invite{}, false, err
	}
	if err := by.check(); err != nil {
		return Invite{}, false, err
	}
	if by.ID == "" {
		return Invite{}, false, errors.New("An invite link is withdrawn by a signed-in person. Sign in again.")
	}
	if now.IsZero() {
		return Invite{}, false, errors.New("Withdrawing an invite link needs when.")
	}
	var inv Invite
	found := false
	err := pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		var err error
		inv, err = scanInvite(tx.QueryRow(ctx, `UPDATE invites SET withdrawn_at = $4
			WHERE id = $3 AND level = $1 AND level_id = $2
			AND used_at IS NULL AND withdrawn_at IS NULL AND expires > $4
			RETURNING `+inviteCols, string(level), levelID, id, now.UTC()))
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		_, err = auditInvite(ctx, tx, by, inv, "invite withdrawn",
			fmt.Sprintf("Withdrew an invite link for the %s role made by %s.", roleTitle(inv.Role), inv.By.Login))
		return err
	})
	if err != nil || !found {
		return Invite{}, false, err
	}
	return inv, true, nil
}

// inviteWithdrawnGone is the audit summary of an open invite link for
// role withdrawn because whoever made it deleted their account (#4758).
func inviteWithdrawnGone(role string) string {
	return fmt.Sprintf("Withdrew an invite link for the %s role: whoever made it deleted their account.", roleTitle(role))
}

// OpenInvites returns the level's open invites at now (at most
// MaxOpenInvites), oldest first. They never carry a token or its hash.
func (db *DB) OpenInvites(ctx context.Context, level levels.Kind, levelID string, now time.Time) ([]Invite, error) {
	if err := checkGrantLevel(level, levelID); err != nil {
		return nil, err
	}
	rows, err := db.pool.Query(ctx, `SELECT `+inviteCols+` FROM invites
		WHERE level = $1 AND level_id = $2 AND used_at IS NULL AND withdrawn_at IS NULL AND expires > $3
		ORDER BY created, id LIMIT $4`, string(level), levelID, now.UTC(), MaxOpenInvites)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Invite
	for rows.Next() {
		inv, err := scanInvite(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, inv)
	}
	return out, rows.Err()
}

// AcceptInvite accepts the invite whose token is token for who, and adds
// its grant to who's account, in one transaction: one update that
// succeeds only while the invite is unused, not withdrawn and not expired
// marks it used, so of two accepts at once only one gives a grant. It
// returns the invite as used (with LevelName) and the grant's change; the
// grant is made by the invite's maker, and the accept is in the audit log
// by who, written in the same transaction. It is refused with ErrInviteUnknown,
// ErrInviteUsed, ErrInviteWithdrawn or ErrInviteExpired, and with
// ErrInviteHigherRole when who already has a higher role at the level
// (accepting never lowers a role; the invite stays open). Any refusal
// leaves the invite as it was.
func (db *DB) AcceptInvite(ctx context.Context, token string, who InviteAccept) (Invite, GrantChange, error) {
	if who.Account <= 0 {
		return Invite{}, GrantChange{}, errors.New("An invite link is accepted while signed in. Sign in, then open the link again.")
	}
	if who.At.IsZero() {
		return Invite{}, GrantChange{}, errors.New("Accepting an invite link needs when.")
	}
	accepter := Who{ID: who.CodeHostUserID, Login: who.Login}
	if accepter.ID == "" || accepter.check() != nil {
		return Invite{}, GrantChange{}, errors.New("An invite link is accepted while signed in. Sign in, then open the link again.")
	}
	if !inviteTokenShape(token) {
		return Invite{}, GrantChange{}, ErrInviteUnknown
	}
	at := who.At.UTC()
	hash := inviteTokenHash(token)
	var inv Invite
	var change GrantChange
	err := pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		var err error
		inv, err = scanInvite(tx.QueryRow(ctx, `UPDATE invites SET used_by = $2, used_at = $3
			WHERE token_hash = $1 AND used_at IS NULL AND withdrawn_at IS NULL AND expires > $3
			RETURNING `+inviteCols, hash, strconv.FormatInt(who.Account, 10), at))
		if errors.Is(err, pgx.ErrNoRows) {
			return inviteRefusal(ctx, tx, hash, at)
		}
		if err != nil {
			return err
		}
		// The invite's role at its level, checked as any grant is (fail
		// closed: a row with a role an invite can't give gives nothing).
		if err := checkInviteRole(inv.Role); err != nil {
			return err
		}
		g := Grant{Level: inv.Level, LevelID: inv.LevelID, GranteeKind: GranteeAccount,
			Grantee: strconv.FormatInt(who.Account, 10), CodeHost: who.CodeHost, CodeHostUserID: who.CodeHostUserID,
			Role: inv.Role, By: inv.By, At: at}
		if err := g.check(); err != nil {
			return err
		}
		change, err = addGrantTx(ctx, tx, g, true, GrantOwner)
		if errors.Is(err, errGrantWouldLower) {
			return ErrInviteHigherRole
		}
		if err != nil {
			return err
		}
		ref, err := auditInvite(ctx, tx, accepter, inv, "invite accepted",
			fmt.Sprintf("Accepted an invite link from %s for the %s role.", inv.By.Login, roleTitle(inv.Role)))
		inv.LevelName = ref.Name
		return err
	})
	if err != nil {
		return Invite{}, GrantChange{}, err
	}
	return inv, change, nil
}

// inviteTokenShape reports whether token could be an invite's token: it
// has the prefix and isn't too long to hash.
func inviteTokenShape(token string) bool {
	return token != "" && len(token) <= maxInviteToken && strings.HasPrefix(token, inviteTokenPrefix)
}

// inviteClosed says why inv can't be accepted at at (used, withdrawn or
// expired), or nil while it is open.
func inviteClosed(inv Invite, at time.Time) error {
	switch {
	case !inv.UsedAt.IsZero():
		return ErrInviteUsed
	case !inv.WithdrawnAt.IsZero():
		return ErrInviteWithdrawn
	case !inv.Expires.After(at):
		return ErrInviteExpired
	}
	return nil
}

// inviteRefusal says why the invite with hash can't be accepted at at.
func inviteRefusal(ctx context.Context, tx pgx.Tx, hash string, at time.Time) error {
	inv, err := scanInvite(tx.QueryRow(ctx, `SELECT `+inviteCols+` FROM invites WHERE token_hash = $1`, hash))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return ErrInviteUnknown
	case err != nil:
		return err
	}
	if err := inviteClosed(inv, at); err != nil {
		return err
	}
	// Open after all: the update lost to a change this read doesn't see.
	// Refuse rather than guess (fail closed); a new try decides again.
	return errors.New("Accepting this invite link didn't go through. Open the link and try again.")
}

// InvitePreview is what an open invite gives, before it is accepted: the
// invite (with LevelName) and how many repositories its level has, whose
// settings, stats and task titles its role shows. ReposKnown is false
// when they can't be counted: an organization whose name isn't stored
// (its repositories are kept by name), so Repos 0 never stands for "not
// known".
type InvitePreview struct {
	Invite     Invite
	Repos      int
	ReposKnown bool
}

// PreviewInvite reads the invite whose token is token as it is at now,
// changing nothing (a read-only transaction): its level (with its name),
// its role and the number of repositories at its level, the
// organization's repositories that hold a place on this server or the
// project's. It is refused as AcceptInvite would be, with
// ErrInviteUnknown, ErrInviteUsed, ErrInviteWithdrawn or
// ErrInviteExpired, so it tells nothing about a link that isn't open,
// and nothing without the token.
func (db *DB) PreviewInvite(ctx context.Context, token string, now time.Time) (InvitePreview, error) {
	if !inviteTokenShape(token) {
		return InvitePreview{}, ErrInviteUnknown
	}
	if now.IsZero() {
		return InvitePreview{}, errors.New("Looking at an invite link needs when.")
	}
	var out InvitePreview
	err := pgx.BeginTxFunc(ctx, db.pool, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		inv, err := scanInvite(tx.QueryRow(ctx, `SELECT `+inviteCols+` FROM invites WHERE token_hash = $1`, inviteTokenHash(token)))
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return ErrInviteUnknown
		case err != nil:
			return err
		}
		if err := inviteClosed(inv, now.UTC()); err != nil {
			return err
		}
		// Fail closed, as AcceptInvite: a row with a role an invite can't
		// give shows nothing.
		if err := checkInviteRole(inv.Role); err != nil {
			return err
		}
		ref, err := grantLevelRef(ctx, tx, inv.Level, inv.LevelID)
		if err != nil {
			return err
		}
		inv.LevelName = ref.Name
		switch inv.Level {
		case levels.Org:
			if ref.Name != "" {
				out.ReposKnown = true
				err = tx.QueryRow(ctx, `SELECT count(*) FROM org_repos WHERE org = $1 AND freed IS NULL`,
					strings.ToLower(ref.Name)).Scan(&out.Repos)
			}
		case levels.Project:
			out.ReposKnown = true
			err = tx.QueryRow(ctx, `SELECT count(*) FROM project_repos WHERE project_id::text = $1`, ref.ID).Scan(&out.Repos)
		}
		out.Invite = inv
		return err
	})
	if err != nil {
		return InvitePreview{}, err
	}
	return out, nil
}
