package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/integration/secret"
	"github.com/mergepace/mergepace/internal/store"
	"github.com/mergepace/mergepace/internal/web"
)

const orgKeysTestKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// memOrgKeys is an in-memory secret.OrgKeys.
type memOrgKeys struct {
	mu      sync.Mutex
	byOrg   map[string]string
	wrapped map[string][]byte
	fail    bool
}

func (m *memOrgKeys) OrgKey(_ context.Context, org string) (string, []byte, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return "", nil, false, errors.New("down")
	}
	id, ok := m.byOrg[org]
	return id, m.wrapped[id], ok, nil
}

func (m *memOrgKeys) OrgKeyByID(_ context.Context, id string) ([]byte, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w, ok := m.wrapped[id]
	return w, ok, nil
}

func (m *memOrgKeys) AddOrgKey(_ context.Context, org, id string, wrapped []byte) (string, []byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return "", nil, errors.New("down")
	}
	if m.byOrg == nil {
		m.byOrg, m.wrapped = map[string]string{}, map[string][]byte{}
	}
	if have, ok := m.byOrg[org]; ok {
		return have, m.wrapped[have], nil
	}
	m.byOrg[org], m.wrapped[id] = id, wrapped
	return id, wrapped, nil
}

// memSecrets is an in-memory orgSecretsDB: rows by table and ID.
type memSecrets struct {
	rows  map[string]map[string]store.ServerSealed
	reads int
	drops int // DropUnusedMovedKeys calls
}

func (m *memSecrets) DropUnusedMovedKeys(context.Context) error {
	m.drops++
	return nil
}

func (m *memSecrets) ServerSealedOrgSecrets(_ context.Context, table, after string, limit int) ([]store.ServerSealed, error) {
	m.reads++
	var ids []string
	for id, r := range m.rows[table] {
		if id > after && r.Sealed[0] == 1 {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	var out []store.ServerSealed
	for _, id := range ids {
		if len(out) == limit {
			break
		}
		out = append(out, m.rows[table][id])
	}
	return out, nil
}

func (m *memSecrets) ResealOrgSecret(_ context.Context, s store.ServerSealed, sealed []byte) (bool, error) {
	r := m.rows[s.Table][s.ID]
	if !bytes.Equal(r.Sealed, s.Sealed) {
		return false, nil
	}
	r.Sealed = sealed
	m.rows[s.Table][s.ID] = r
	return true, nil
}

func hostedSealer(t *testing.T, keys secret.OrgKeys) *secret.Sealer {
	t.Helper()
	s, err := secret.NewSealer(orgKeysTestKey)
	if err != nil {
		t.Fatal(err)
	}
	s.UseOrgKeys(keys, true)
	return s
}

func testReseal(db orgSecretsDB, sealer *secret.Sealer) orgReseal {
	r := newOrgReseal(func() orgSecretsDB { return db }, sealer, slog.New(slog.NewTextHandler(io.Discard, nil)))
	r.sleep = func(ctx context.Context, _ time.Duration) bool { return ctx.Err() == nil }
	r.batch = 2
	return r
}

// The re-seal moves every organization's secret still sealed with the
// server key onto its organization's key, in batches; one the server key
// can't open is left as it is and doesn't stop the others.
func TestOrgResealMovesSecrets(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	keys := &memOrgKeys{}
	sealer := hostedSealer(t, keys)
	other, err := secret.NewSealer("fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210")
	if err != nil {
		t.Fatal(err)
	}
	db := &memSecrets{rows: map[string]map[string]store.ServerSealed{store.ServerSealedLaunchers: {}, store.ServerSealedConnections: {}}}
	add := func(table, id, org string, sealed []byte) {
		db.rows[table][id] = store.ServerSealed{Table: table, ID: id, Org: org, Sealed: sealed}
	}
	for _, l := range []struct{ id, org string }{{"l-1", "acme"}, {"l-2", "acme"}, {"l-3", "beta"}, {"l-5", "beta"}} {
		add(store.ServerSealedLaunchers, l.id, l.org, sealer.Seal(l.id, "secret-"+l.id))
	}
	add(store.ServerSealedLaunchers, "l-4", "acme", other.Seal("l-4", "old key"))
	add(store.ServerSealedConnections, "c-1", "beta", sealer.Seal("c-1", `{"token":"t"}`))
	r := testReseal(db, sealer)
	if got := r.once(ctx); got != 5 {
		t.Errorf("moved %d, want 5", got)
	}
	for table, rows := range db.rows {
		for id, row := range rows {
			if id == "l-4" {
				if row.Sealed[0] != 1 {
					t.Errorf("the secret that can't be opened was changed")
				}
				continue
			}
			if row.Sealed[0] != 2 {
				t.Errorf("%s %s still on the server key", table, id)
			}
			plain, err := sealer.OpenContext(ctx, id, row.Sealed)
			if err != nil || (table == store.ServerSealedLaunchers && plain != "secret-"+id) {
				t.Errorf("%s after the move: %q, %v", id, plain, err)
			}
		}
	}
	if len(keys.byOrg) != 2 {
		t.Errorf("keys: %v", keys.byOrg)
	}
	// Nothing left: the next run moves nothing.
	if got := r.once(ctx); got != 0 {
		t.Errorf("second run moved %d", got)
	}
}

// Without an organization's key nothing is sealed with another one: the
// secret stays as it was, and the run stops until the next one.
func TestOrgResealFailsClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	keys := &memOrgKeys{fail: true}
	sealer := hostedSealer(t, keys)
	before := sealer.Seal("l-1", "s")
	db := &memSecrets{rows: map[string]map[string]store.ServerSealed{store.ServerSealedLaunchers: {
		"l-1": {Table: store.ServerSealedLaunchers, ID: "l-1", Org: "acme", Sealed: before},
	}}}
	if got := testReseal(db, sealer).once(ctx); got != 0 {
		t.Errorf("moved %d without a key", got)
	}
	if !bytes.Equal(db.rows[store.ServerSealedLaunchers]["l-1"].Sealed, before) || db.reads != 1 {
		t.Errorf("changed, or read on after the failure (%d reads)", db.reads)
	}
	// No database: nothing read.
	r := testReseal(nil, sealer)
	r.db = func() orgSecretsDB { return nil }
	if got := r.once(ctx); got != 0 {
		t.Errorf("moved %d without a database", got)
	}
}

// The sealer's store answers ErrNoDatabase while the database isn't open,
// so a hosted server seals nothing then (fail closed); one that isn't
// hosted seals with the server key as before.
func TestUseOrgKeys(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	noDB := func() *store.DB { return nil }
	hosted, err := secret.NewSealer(orgKeysTestKey)
	if err != nil {
		t.Fatal(err)
	}
	useOrgKeys(hosted, noDB, true)
	if _, err := hosted.SealOrg(ctx, "acme", "l-1", "s"); !errors.Is(err, secret.ErrNoOrgKey) {
		t.Errorf("hosted, no database: %v", err)
	}
	if _, _, _, err := (orgKeysDB{noDB}).OrgKey(ctx, "acme"); !errors.Is(err, web.ErrNoDatabase) {
		t.Errorf("OrgKey without a database: %v", err)
	}
	if _, _, err := (orgKeysDB{noDB}).OrgKeyByID(ctx, "00"); !errors.Is(err, web.ErrNoDatabase) {
		t.Errorf("OrgKeyByID without a database: %v", err)
	}
	selfHosted, _ := secret.NewSealer(orgKeysTestKey)
	useOrgKeys(selfHosted, noDB, false)
	if b, err := selfHosted.SealOrg(ctx, "acme", "l-1", "s"); err != nil || b[0] != 1 {
		t.Errorf("not hosted: %v", err)
	}
	useOrgKeys(nil, noDB, true) // no MERGEPACE_TOKEN_KEY: nothing to do
}

// An organization whose key was wrapped with another server key can't have
// its secrets moved (trying again doesn't help): they stay as they are and
// the others still move, though they come later in ID order.
func TestOrgResealSkipsAKeyOfAnotherServerKey(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	keys := &memOrgKeys{}
	old, err := secret.NewSealer("fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210")
	if err != nil {
		t.Fatal(err)
	}
	old.UseOrgKeys(keys, true)
	if _, err := old.SealOrg(ctx, "acme", "l-0", "x"); err != nil { // acme's key, on the old server key
		t.Fatal(err)
	}
	sealer := hostedSealer(t, keys)
	before := sealer.Seal("l-1", "acme-secret")
	db := &memSecrets{rows: map[string]map[string]store.ServerSealed{
		store.ServerSealedLaunchers: {
			"l-1": {Table: store.ServerSealedLaunchers, ID: "l-1", Org: "acme", Sealed: before},
			"l-2": {Table: store.ServerSealedLaunchers, ID: "l-2", Org: "beta", Sealed: sealer.Seal("l-2", "beta-secret")},
		},
		store.ServerSealedConnections: {
			"c-1": {Table: store.ServerSealedConnections, ID: "c-1", Org: "beta", Sealed: sealer.Seal("c-1", "t")},
		},
	}}
	var logs bytes.Buffer
	r := testReseal(db, sealer)
	r.log = slog.New(slog.NewTextHandler(&logs, nil))
	if got := r.once(ctx); got != 2 {
		t.Errorf("moved %d, want 2 (beta's)", got)
	}
	if !bytes.Equal(db.rows[store.ServerSealedLaunchers]["l-1"].Sealed, before) {
		t.Error("acme's secret was changed")
	}
	for table, id := range map[string]string{store.ServerSealedLaunchers: "l-2", store.ServerSealedConnections: "c-1"} {
		if db.rows[table][id].Sealed[0] != 2 {
			t.Errorf("%s %s wasn't moved", table, id)
		}
	}
	if !bytes.Contains(logs.Bytes(), []byte("another MERGEPACE_TOKEN_KEY")) {
		t.Errorf("not logged:\n%s", logs.String())
	}
}

// Each run deletes the deleted organizations' keys nothing uses any more,
// even when it finds no secret to move (their secrets were deleted, not
// re-sealed).
func TestOrgResealDropsUnusedMovedKeys(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := &memSecrets{rows: map[string]map[string]store.ServerSealed{store.ServerSealedLaunchers: {}, store.ServerSealedConnections: {}}}
	r := testReseal(db, hostedSealer(t, &memOrgKeys{}))
	if got := r.once(ctx); got != 0 || db.drops != 1 {
		t.Errorf("moved %d, dropped unused keys %d times; want 0 and 1", got, db.drops)
	}
	if r.once(ctx); db.drops != 2 {
		t.Errorf("the next run dropped unused keys %d times in all, want 2", db.drops)
	}
}

// A task webhook's secret on the server key is moved onto its
// organization's key too: opened and sealed again for the ID it is sealed
// for (store.TaskHookSealID), not its row's.
func TestOrgResealMovesTaskHookSecrets(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	sealer := hostedSealer(t, &memOrgKeys{})
	db := &memSecrets{rows: map[string]map[string]store.ServerSealed{store.ServerSealedTaskHooks: {
		"acme/app": {Table: store.ServerSealedTaskHooks, ID: "acme/app", Org: "acme", Sealed: sealer.Seal(store.TaskHookSealID("acme/app"), "hook-secret")},
	}}}
	if got := testReseal(db, sealer).once(ctx); got != 1 {
		t.Fatalf("moved %d, want 1", got)
	}
	row := db.rows[store.ServerSealedTaskHooks]["acme/app"]
	if row.Sealed[0] != 2 {
		t.Fatal("still on the server key")
	}
	if plain, err := sealer.OpenContext(ctx, store.TaskHookSealID("acme/app"), row.Sealed); err != nil || plain != "hook-secret" {
		t.Errorf("after the move: %v, same %v", err, plain == "hook-secret")
	}
}
