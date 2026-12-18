package store

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/integration/secret"
)

// A repository's task webhook secret is made once (32 random bytes as
// hex), kept only sealed, opened again for the same repository in any
// case, and replaced by a rotation, after which the old one is gone.
func TestTaskHookSecret(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	s, err := secret.NewSealer(orgKeysTestKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, found, err := db.OpenTaskHookSecret(ctx, "acme/app", s); err != nil || found {
		t.Fatalf("before one is made: found %v, %v", found, err)
	}
	plain, made, err := db.MakeTaskHookSecret(ctx, "Acme/App", s, now)
	if err != nil || !made {
		t.Fatalf("make: made %v, %v", made, err)
	}
	if len(plain) != 2*TaskHookSecretBytes || strings.Trim(plain, "0123456789abcdef") != "" {
		t.Fatalf("secret %q isn't %d bytes as hex", plain, TaskHookSecretBytes)
	}
	var sealed []byte
	if err := db.pool.QueryRow(ctx, `SELECT secret FROM task_hook_secrets WHERE id = 'acme/app'`).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte(plain)) {
		t.Fatal("the secret is stored as it is")
	}
	if err := secret.CheckSealed(sealed); err != nil {
		t.Fatalf("stored value isn't sealed: %v", err)
	}
	if again, made, err := db.MakeTaskHookSecret(ctx, "acme/app", s, now); err != nil || made || again != "" {
		t.Fatalf("make again: %q, made %v, %v; want the first kept", again, made, err)
	}
	if got, found, err := db.OpenTaskHookSecret(ctx, "ACME/app", s); err != nil || !found || got != plain {
		t.Fatalf("open: found %v, %v, same %v", found, err, got == plain)
	}
	if _, found, err := db.OpenTaskHookSecret(ctx, "acme/other", s); err != nil || found {
		t.Fatalf("another repository: found %v, %v", found, err)
	}
	rotated, err := db.RotateTaskHookSecret(ctx, "acme/app", s, now.Add(time.Hour))
	if err != nil || rotated == "" || rotated == plain {
		t.Fatalf("rotate: %v, new %v", err, rotated != plain)
	}
	if got, _, err := db.OpenTaskHookSecret(ctx, "acme/app", s); err != nil || got != rotated {
		t.Fatalf("after rotating: %v, the new one %v, the old one %v", err, got == rotated, got == plain)
	}
	// Rotating a repository with none makes one.
	if fresh, err := db.RotateTaskHookSecret(ctx, "acme/new", s, now); err != nil || fresh == "" {
		t.Fatalf("rotate without one: %v", err)
	}
	// No sealer: nothing is made or opened.
	if _, _, err := db.MakeTaskHookSecret(ctx, "acme/none", nil, now); err == nil {
		t.Fatal("made without a sealer")
	}
	if _, err := db.RotateTaskHookSecret(ctx, "acme/app", nil, now); err == nil {
		t.Fatal("rotated without a sealer")
	}
	if _, _, err := db.OpenTaskHookSecret(ctx, "acme/app", nil); err == nil {
		t.Fatal("opened without a sealer")
	}
}

// A secret sealed under one key doesn't open with another, nor when it is
// copied onto another repository's row.
func TestTaskHookSecretOtherKey(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	s, err := secret.NewSealer(orgKeysTestKey)
	if err != nil {
		t.Fatal(err)
	}
	other, err := secret.NewSealer("f1e2d3c4b5a69788f1e2d3c4b5a69788f1e2d3c4b5a69788f1e2d3c4b5a69780")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.MakeTaskHookSecret(ctx, "acme/app", s, now); err != nil {
		t.Fatal(err)
	}
	if got, found, err := db.OpenTaskHookSecret(ctx, "acme/app", other); !errors.Is(err, secret.ErrCantOpen) || !found || got != "" {
		t.Fatalf("other key: %q, found %v, %v; want ErrCantOpen", got, found, err)
	}
	if _, err := db.pool.Exec(ctx, `INSERT INTO task_hook_secrets (id, secret, made_at)
		SELECT 'acme/copy', secret, made_at FROM task_hook_secrets WHERE id = 'acme/app'`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.OpenTaskHookSecret(ctx, "acme/copy", s); !errors.Is(err, secret.ErrCantOpen) {
		t.Fatalf("copied onto another repository: %v; want ErrCantOpen", err)
	}
}

// A signature counts once per repository (in any case) until it expires;
// past TaskHookSeenMax at once, new ones are refused.
func TestFirstTaskHookRequest(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	window := 5 * time.Minute
	first := func(repo, sig string, at time.Time) bool {
		t.Helper()
		ok, err := db.FirstTaskHookRequest(ctx, repo, sig, at, at.Add(-2*window))
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !first("acme/app", "sha256=ab", t0) {
		t.Fatal("a new signature isn't first")
	}
	if first("Acme/App", "sha256=AB", t0.Add(time.Minute)) {
		t.Fatal("the same signature (other case) counted again")
	}
	if !first("acme/other", "sha256=ab", t0) {
		t.Fatal("another repository's signature isn't its own")
	}
	if !first("acme/app", "sha256=ab", t0.Add(2*window+time.Second)) {
		t.Fatal("an expired signature is still kept")
	}
	// Forgotten (in any case), it counts as new again; another
	// repository's stays.
	if !first("acme/forget", "sha256=cd", t0) || !first("acme/keep", "sha256=cd", t0) {
		t.Fatal("new signatures aren't first")
	}
	if err := db.ForgetTaskHookRequest(ctx, "Acme/Forget", "sha256=CD"); err != nil {
		t.Fatal(err)
	}
	if !first("acme/forget", "sha256=cd", t0) {
		t.Fatal("a forgotten signature still counts")
	}
	if first("acme/keep", "sha256=cd", t0) {
		t.Fatal("forgetting one repository's signature forgot another's")
	}
	if _, err := db.FirstTaskHookRequest(ctx, "acme/app", "", t0, t0); err == nil {
		t.Fatal("an empty signature was saved")
	}
	at := t0.Add(time.Hour)
	if _, err := db.pool.Exec(ctx, `INSERT INTO task_hook_seen (repo_key, sig, seen_at)
		SELECT 'acme/busy', 'sha256=' || g, $1 FROM generate_series(1, $2) g`, at, TaskHookSeenMax); err != nil {
		t.Fatal(err)
	}
	if _, err := db.FirstTaskHookRequest(ctx, "acme/busy", fmt.Sprintf("sha256=%x", TaskHookSeenMax+1), at, at.Add(-window)); !errors.Is(err, ErrTaskHookBusy) {
		t.Fatalf("past the most: %v, want ErrTaskHookBusy", err)
	}
}

// downOrgKeys is a secret.OrgKeys whose database doesn't answer.
type downOrgKeys struct{}

func (downOrgKeys) OrgKey(context.Context, string) (string, []byte, bool, error) {
	return "", nil, false, errors.New("down")
}
func (downOrgKeys) OrgKeyByID(context.Context, string) ([]byte, bool, error) {
	return nil, false, errors.New("down")
}
func (downOrgKeys) AddOrgKey(context.Context, string, string, []byte) (string, []byte, error) {
	return "", nil, errors.New("down")
}

// With organization keys on, a task webhook's secret is sealed with its
// repository's organization's key, made and rotated alike. Deleting the
// organization's data (and its key) leaves it as if there were none, even
// on a copy that still has the key in memory; another organization's
// stays. When the organization's key can't be read, nothing is sealed
// with another key instead, and the secret it has is kept.
func TestTaskHookSecretOrgKey(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	hosted := hostedTestSealer(t, orgKeysTestKey, db)
	sealedOf := func(repo string) []byte {
		t.Helper()
		var sealed []byte
		if err := db.pool.QueryRow(ctx, `SELECT secret FROM task_hook_secrets WHERE id = $1`, repo).Scan(&sealed); err != nil {
			t.Fatal(err)
		}
		return sealed
	}
	onKeyOf := func(what, repo, org string) {
		t.Helper()
		id, _, found, err := db.OrgKey(ctx, org)
		if err != nil || !found {
			t.Fatalf("%s: %s has no key: %v", what, org, err)
		}
		if sealed := sealedOf(repo); sealed[0] != 2 || hexKeyID(sealed) != id {
			t.Fatalf("%s: not sealed with %s's key", what, org)
		}
	}
	plain, made, err := db.MakeTaskHookSecret(ctx, "Acme/App", hosted, now)
	if err != nil || !made {
		t.Fatalf("make: made %v, %v", made, err)
	}
	onKeyOf("made", "acme/app", "acme")
	if got, found, err := db.OpenTaskHookSecret(ctx, "acme/app", hosted); err != nil || !found || got != plain {
		t.Fatalf("open: found %v, %v, same %v", found, err, got == plain)
	}
	rotated, err := db.RotateTaskHookSecret(ctx, "acme/app", hosted, now)
	if err != nil {
		t.Fatal(err)
	}
	onKeyOf("rotated", "acme/app", "acme")
	if got, _, err := db.OpenTaskHookSecret(ctx, "acme/app", hosted); err != nil || got != rotated {
		t.Fatalf("open after rotating: %v, same %v", err, got == rotated)
	}
	beta, _, err := db.MakeTaskHookSecret(ctx, "beta/web", hosted, now)
	if err != nil {
		t.Fatal(err)
	}
	onKeyOf("another organization's", "beta/web", "beta")

	down := hostedTestSealer(t, orgKeysTestKey, db)
	down.UseOrgKeys(downOrgKeys{}, true)
	if _, _, err := db.MakeTaskHookSecret(ctx, "acme/down", down, now); err == nil {
		t.Fatal("made without the organization's key")
	}
	if _, found, _ := db.OpenTaskHookSecret(ctx, "acme/down", hosted); found {
		t.Fatal("a secret was saved without the organization's key")
	}
	before := sealedOf("acme/app")
	if _, err := db.RotateTaskHookSecret(ctx, "acme/app", down, now); err == nil {
		t.Fatal("rotated without the organization's key")
	}
	if !bytes.Equal(sealedOf("acme/app"), before) {
		t.Fatal("a failed rotation changed the secret")
	}

	if _, err := db.AskOrgDelete(ctx, OrgDelete{Org: "acme", Host: "github.com", OwnerID: "7", By: "octo"}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.FirstTaskHookRequest(ctx, "acme/app", "sha256=ab", now, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.FirstTaskHookRequest(ctx, "beta/web", "sha256=ab", now, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	finishOrgDelete(t, db, now)
	for table, want := range map[string]string{"task_hook_secrets": "id", "task_hook_seen": "repo_key"} {
		var left []string
		rows, err := db.pool.Query(ctx, `SELECT `+want+` FROM `+table+` ORDER BY 1`)
		if err == nil {
			left, err = pgx.CollectRows(rows, pgx.RowTo[string])
		}
		if err != nil || !slices.Equal(left, []string{"beta/web"}) {
			t.Errorf("%s after acme's data was deleted: %v, %v; want only beta's", table, left, err)
		}
	}
	for name, s := range map[string]*secret.Sealer{"this copy": hosted, "a fresh copy": hostedTestSealer(t, orgKeysTestKey, db)} {
		if got, found, err := db.OpenTaskHookSecret(ctx, "acme/app", s); err != nil || found || got != "" {
			t.Errorf("%s, after acme's data was deleted: %q, found %v, %v; want none", name, got, found, err)
		}
		if got, found, err := db.OpenTaskHookSecret(ctx, "beta/web", s); err != nil || !found || got != beta {
			t.Errorf("%s, beta's: found %v, %v, same %v", name, found, err, got == beta)
		}
	}
}

// TaskHookSecretInfo says whether a secret was made, and when, without
// opening it: none before, made after, and one that needs a new secret
// after a rename (an empty secret).
func TestTaskHookSecretInfo(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	s, err := secret.NewSealer(orgKeysTestKey)
	if err != nil {
		t.Fatal(err)
	}
	if st, at, err := db.TaskHookSecretInfo(ctx, "acme/app"); err != nil || st != TaskHookNoSecret || !at.IsZero() {
		t.Fatalf("before one is made: %v, %v, %v", st, at, err)
	}
	if _, _, err := db.MakeTaskHookSecret(ctx, "acme/app", s, now); err != nil {
		t.Fatal(err)
	}
	if st, at, err := db.TaskHookSecretInfo(ctx, "Acme/App"); err != nil || st != TaskHookSecretMade || !at.Equal(now) {
		t.Fatalf("made: %v, %v, %v", st, at, err)
	}
	if _, err := db.pool.Exec(ctx, `INSERT INTO task_hook_secrets (id, secret, made_at) VALUES ('acme/moved', '', $1)`, now); err != nil {
		t.Fatal(err)
	}
	if st, _, err := db.TaskHookSecretInfo(ctx, "acme/moved"); err != nil || st != TaskHookSecretNeedsNew {
		t.Fatalf("renamed: %v, %v", st, err)
	}
}

// LastTaskHookChange finds the newest change the webhook made to a
// repository's list, and nothing older than since, by anyone else, or of
// another kind or repository.
func TestLastTaskHookChange(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	if _, ok, err := db.LastTaskHookChange(ctx, "acme/app", "webhook", now.Add(-time.Hour)); err != nil || ok {
		t.Fatalf("none yet: %v, %v", ok, err)
	}
	list := []events.Event{
		{At: now.Add(-50 * time.Minute), Repo: "acme/app", Kind: events.TaskAdded, Agent: "webhook", Task: "LIN-1", Detail: "Old one"},
		{At: now.Add(-20 * time.Minute), Repo: "acme/app", Kind: events.TaskRemoved, Agent: "webhook", Task: "LIN-2", Detail: "Fix the login page"},
		{At: now.Add(-10 * time.Minute), Repo: "acme/app", Kind: events.TaskAdded, Agent: "octo", Task: "mp-1", Detail: "By a person"},
		{At: now.Add(-5 * time.Minute), Repo: "acme/app", Kind: events.ClaimGranted, Agent: "webhook", Task: "LIN-2"},
		{At: now.Add(-time.Minute), Repo: "acme/other", Kind: events.TaskAdded, Agent: "webhook", Task: "LIN-3"},
	}
	if err := db.AddEvents(ctx, list, now); err != nil {
		t.Fatal(err)
	}
	e, ok, err := db.LastTaskHookChange(ctx, "Acme/App", "webhook", now.Add(-time.Hour))
	if err != nil || !ok || e.Kind != events.TaskRemoved || e.Task != "LIN-2" || e.Detail != "Fix the login page" || !e.At.Equal(now.Add(-20*time.Minute)) {
		t.Fatalf("got %+v, %v, %v; want LIN-2's removal", e, ok, err)
	}
	if _, ok, err := db.LastTaskHookChange(ctx, "acme/app", "webhook", now.Add(-15*time.Minute)); err != nil || ok {
		t.Fatalf("since after it: %v, %v", ok, err)
	}
}
