package store

// The secret of each repository's signed task webhook (#254; tasks design,
// "Webhook intake"): Mergepace makes it (32 random bytes, as hex), shows
// it once, and keeps it only sealed: with the repository's organization's
// key on a hosted server (secret.Sealer.SealOrg), with the server key
// otherwise. Rotating
// replaces it, so the old one stops at once. The seal is bound to the
// repository's name (TaskHookSealID), so a renamed or moved repository's
// secret can't be opened under its new name: RenameRepo moves the row to
// the new name as needing a new secret (an empty secret), and the old
// name keeps nothing. The signatures of requests
// already acted on are kept for the time a timestamp is allowed, so the
// same request sent again does nothing.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/integration/secret"
	"github.com/mergepace/mergepace/internal/orglimits"
)

// TaskHookSecretBytes is how many random bytes a task webhook's secret
// has; it is shown as twice as many hex characters.
const TaskHookSecretBytes = 32

// TaskHookSeenMax bounds the signatures kept per repository at once: past
// it, a new request is refused (FirstTaskHookRequest answers false) rather
// than its signature forgotten.
const TaskHookSeenMax = 1000

// ErrTaskHookNeedsNew is OpenTaskHookSecret's answer for a repository
// renamed or moved since its secret was made (RenameRepo): the secret was
// sealed for the old name, so a new one must be made (MakeTaskHookSecret
// or RotateTaskHookSecret) before a request is let in.
var ErrTaskHookNeedsNew = errors.New("store: the repository was renamed or moved since its task webhook secret was made; make a new secret")

// errNoSealer is returned when there is no key to seal or open a secret
// with.
var errNoSealer = errors.New("store: no sealer for the task webhook's secret: set MERGEPACE_TOKEN_KEY")

// TaskHookSealID is the record a repository's task webhook secret is
// sealed for (secret.Sealer.Seal's id): "task-hook:" and the repository in
// lower case, unlike any launcher's or connection's ID.
func TaskHookSealID(repo string) string { return "task-hook:" + strings.ToLower(repo) }

// newTaskHookSecret makes a new secret: TaskHookSecretBytes random bytes
// as hex.
func newTaskHookSecret() string {
	b := make([]byte, TaskHookSecretBytes)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand doesn't fail on supported systems
	}
	return hex.EncodeToString(b)
}

// MakeTaskHookSecret makes repo's task webhook secret, if it has none or
// needs a new one (ErrTaskHookNeedsNew), and returns it: the only time it
// is returned. made is false, and plain empty, when repo has one already:
// it is kept as it is (RotateTaskHookSecret replaces it).
func (db *DB) MakeTaskHookSecret(ctx context.Context, repo string, s *secret.Sealer, now time.Time) (plain string, made bool, err error) {
	if s == nil {
		return "", false, errNoSealer
	}
	plain = newTaskHookSecret()
	sealed, err := sealTaskHookSecret(ctx, repo, s, plain)
	if err != nil {
		return "", false, err
	}
	tag, err := db.pool.Exec(ctx, `INSERT INTO task_hook_secrets (id, secret, made_at) VALUES ($1, $2, $3)
		ON CONFLICT (id) DO UPDATE SET secret = EXCLUDED.secret, made_at = EXCLUDED.made_at
		WHERE length(task_hook_secrets.secret) = 0`, strings.ToLower(repo), sealed, now.UTC())
	if err != nil {
		return "", false, err
	}
	if tag.RowsAffected() == 0 {
		return "", false, nil
	}
	return plain, true, nil
}

// sealTaskHookSecret seals plain, repo's task webhook secret, with the
// key of repo's organization (secret.Sealer.SealOrg: the server key when
// organizations have no keys of their own). When that key can't be read
// or made it fails, and nothing is sealed with another key instead.
func sealTaskHookSecret(ctx context.Context, repo string, s *secret.Sealer, plain string) ([]byte, error) {
	return s.SealOrg(ctx, strings.ToLower(orglimits.OrgOf(repo)), TaskHookSealID(repo), plain)
}

// RotateTaskHookSecret gives repo a new task webhook secret and returns
// it: the only time it is returned. The old one, if any, stops at once.
func (db *DB) RotateTaskHookSecret(ctx context.Context, repo string, s *secret.Sealer, now time.Time) (string, error) {
	if s == nil {
		return "", errNoSealer
	}
	plain := newTaskHookSecret()
	sealed, err := sealTaskHookSecret(ctx, repo, s, plain)
	if err != nil {
		return "", err
	}
	if _, err := db.pool.Exec(ctx, `INSERT INTO task_hook_secrets (id, secret, made_at) VALUES ($1, $2, $3)
		ON CONFLICT (id) DO UPDATE SET secret = EXCLUDED.secret, made_at = EXCLUDED.made_at`,
		strings.ToLower(repo), sealed, now.UTC()); err != nil {
		return "", err
	}
	return plain, nil
}

// OpenTaskHookSecret returns repo's task webhook secret, to check a
// request's signature; found is false when repo has none, or when it was
// sealed with an organization's key that was deleted (its organization's
// data deleted: the secret is gone with it). For a repository renamed or
// moved since its secret was made it is ErrTaskHookNeedsNew, found true. A
// secret that doesn't open otherwise (another server key, or damaged) is
// secret.ErrCantOpen.
func (db *DB) OpenTaskHookSecret(ctx context.Context, repo string, s *secret.Sealer) (plain string, found bool, err error) {
	if s == nil {
		return "", false, errNoSealer
	}
	var sealed []byte
	var keyGone bool
	err = db.pool.QueryRow(ctx, `SELECT secret, substring(secret from 1 for 1) = '\x02'::bytea AND NOT EXISTS (SELECT 1 FROM org_keys k
			WHERE k.id = encode(substring(secret from 2 for 16), 'hex'))
		FROM task_hook_secrets WHERE id = $1`, strings.ToLower(repo)).Scan(&sealed, &keyGone)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && keyGone) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if len(sealed) == 0 {
		return "", true, ErrTaskHookNeedsNew
	}
	plain, err = s.OpenContext(ctx, TaskHookSealID(repo), sealed)
	if err != nil {
		return "", true, err
	}
	return plain, true, nil
}

// moveTaskHookSecret is RenameRepo's part for the task webhook, in its
// transaction: old are the repository's earlier names in lower case (not
// its new one's). Their secrets are deleted, so none stays readable under
// a name that may be another repository's now. The secret was sealed for
// the old name, so it can't be opened under the new one: when there was
// one, or when a row is left under the new name (another repository's
// from before, or one this repository can't be told to own), the new
// name gets a row that needs a new secret (ErrTaskHookNeedsNew), so the
// webhook says so instead of answering as if there were none. A rename
// that only changes case keeps the secret: its row and seal are the same.
func moveTaskHookSecret(ctx context.Context, tx pgx.Tx, old []string, newName string) (int64, error) {
	if len(old) == 0 {
		return 0, nil
	}
	tag, err := tx.Exec(ctx, `DELETE FROM task_hook_secrets WHERE id = ANY($1::text[]) AND id <> lower($2)`, old, newName)
	if err != nil {
		return 0, err
	}
	n := tag.RowsAffected()
	tag, err = tx.Exec(ctx, `INSERT INTO task_hook_secrets (id, secret, made_at)
		SELECT lower($1), '\x'::bytea, clock_timestamp()
		WHERE $2 OR EXISTS (SELECT 1 FROM task_hook_secrets WHERE id = lower($1) AND length(secret) > 0)
		ON CONFLICT (id) DO UPDATE SET secret = EXCLUDED.secret, made_at = EXCLUDED.made_at
		WHERE length(task_hook_secrets.secret) > 0`, newName, n > 0)
	if err != nil {
		return 0, err
	}
	return n + tag.RowsAffected(), nil
}

// ErrTaskHookBusy is FirstTaskHookRequest's answer when TaskHookSeenMax
// signatures of the repository are kept already.
var ErrTaskHookBusy = errors.New("store: too many task webhook requests for the repository just now")

// FirstTaskHookRequest saves that a request to repo's task webhook signed
// sig arrived at at, and reports whether it is the first with that
// signature (in any case) since expired (signatures saved before it are
// deleted). When TaskHookSeenMax signatures of repo are kept already it
// is ErrTaskHookBusy, so a flood is refused rather than a signature
// forgotten.
func (db *DB) FirstTaskHookRequest(ctx context.Context, repo, sig string, at, expired time.Time) (bool, error) {
	if sig == "" {
		return false, errors.New("store: a task webhook request needs its signature")
	}
	key := strings.ToLower(repo)
	first := false
	err := pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM task_hook_seen WHERE seen_at <= $1`, expired.UTC()); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM task_hook_seen WHERE repo_key = $1`, key).Scan(&n); err != nil {
			return err
		}
		if n >= TaskHookSeenMax {
			return ErrTaskHookBusy
		}
		tag, err := tx.Exec(ctx, `INSERT INTO task_hook_seen (repo_key, sig, seen_at) VALUES ($1, $2, $3)
			ON CONFLICT (repo_key, sig) DO NOTHING`, key, strings.ToLower(sig), at.UTC())
		if err != nil {
			return err
		}
		first = tag.RowsAffected() > 0
		return nil
	})
	if err != nil {
		return false, err
	}
	return first, nil
}

// ForgetTaskHookRequest deletes that a request to repo's task webhook
// signed sig arrived (in any case), for a request Mergepace didn't act on
// for a reason that goes away (a rate limit, the database), so the same
// request sent again is acted on.
func (db *DB) ForgetTaskHookRequest(ctx context.Context, repo, sig string) error {
	_, err := db.pool.Exec(ctx, `DELETE FROM task_hook_seen WHERE repo_key = $1 AND sig = $2`, strings.ToLower(repo), strings.ToLower(sig))
	return err
}

// TaskHookSecretState is whether a repository has a task webhook secret
// (TaskHookSecretInfo), read without opening it.
type TaskHookSecretState int

const (
	// TaskHookNoSecret: none was made, or it went with its
	// organization's deleted key (OpenTaskHookSecret finds none).
	TaskHookNoSecret TaskHookSecretState = iota
	// TaskHookSecretMade: one was made and is kept, sealed.
	TaskHookSecretMade
	// TaskHookSecretNeedsNew: the repository was renamed or moved since
	// its secret was made (ErrTaskHookNeedsNew).
	TaskHookSecretNeedsNew
)

// TaskHookSecretInfo says whether repo has a task webhook secret, and
// when it was made, without opening it (for the Rules page, which never
// shows a secret again). It answers as OpenTaskHookSecret would find it:
// a secret sealed with an organization's key that was deleted is none. A
// secret that a changed server key can't open still counts as made: only
// opening it would tell.
func (db *DB) TaskHookSecretInfo(ctx context.Context, repo string) (TaskHookSecretState, time.Time, error) {
	var empty, keyGone bool
	var at time.Time
	err := db.pool.QueryRow(ctx, `SELECT length(secret) = 0, substring(secret from 1 for 1) = '\x02'::bytea AND NOT EXISTS (SELECT 1 FROM org_keys k
			WHERE k.id = encode(substring(secret from 2 for 16), 'hex')), made_at
		FROM task_hook_secrets WHERE id = $1`, strings.ToLower(repo)).Scan(&empty, &keyGone, &at)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return TaskHookNoSecret, time.Time{}, nil
	case err != nil:
		return TaskHookNoSecret, time.Time{}, err
	case empty:
		return TaskHookSecretNeedsNew, at.UTC(), nil
	case keyGone:
		return TaskHookNoSecret, time.Time{}, nil
	}
	return TaskHookSecretMade, at.UTC(), nil
}

// taskHookChangeKinds are the events a request to the task webhook leaves
// when Mergepace acts on it (route.Builtin's changes).
var taskHookChangeKinds = []string{events.TaskAdded, events.TaskChanged, events.TaskRemoved}

// LastTaskHookChange returns repo's newest change to its own list made by
// by (the task webhook's name in the activity log) after since: a task
// added, changed or removed. ok is false when there is none. It reads the
// events_repo_at index, newest first, and stops at the first match or at
// since.
func (db *DB) LastTaskHookChange(ctx context.Context, repo, by string, since time.Time) (e events.Event, ok bool, err error) {
	err = db.pool.QueryRow(ctx, `SELECT at, repo, kind, agent, task, detail FROM events
		WHERE lower(repo) = lower($1) AND at > $2 AND agent = $3 AND kind = ANY($4)
		ORDER BY at DESC, id DESC LIMIT 1`, strings.TrimSpace(repo), since.UTC(), by, taskHookChangeKinds).
		Scan(&e.At, &e.Repo, &e.Kind, &e.Agent, &e.Task, &e.Detail)
	if errors.Is(err, pgx.ErrNoRows) {
		return events.Event{}, false, nil
	}
	if err != nil {
		return events.Event{}, false, err
	}
	e.At = e.At.UTC()
	return e, true, nil
}
