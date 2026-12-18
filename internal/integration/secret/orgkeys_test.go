package secret

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// memKeys is an in-memory OrgKeys; fail makes every call fail.
type memKeys struct {
	mu      sync.Mutex
	byOrg   map[string]string
	wrapped map[string][]byte
	reads   int
	fail    bool
	// deleting makes AddOrgKey refuse, as while the organizations' data
	// is being deleted.
	deleting map[string]bool
}

func newMemKeys() *memKeys {
	return &memKeys{byOrg: map[string]string{}, wrapped: map[string][]byte{}}
}

var errDown = errors.New("database down")

func (m *memKeys) OrgKey(_ context.Context, org string) (string, []byte, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reads++
	if m.fail {
		return "", nil, false, errDown
	}
	id, ok := m.byOrg[org]
	return id, m.wrapped[id], ok, nil
}

func (m *memKeys) OrgKeyByID(_ context.Context, id string) ([]byte, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reads++
	if m.fail {
		return nil, false, errDown
	}
	w, ok := m.wrapped[id]
	return w, ok, nil
}

func (m *memKeys) AddOrgKey(_ context.Context, org, id string, wrapped []byte) (string, []byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return "", nil, errDown
	}
	if m.deleting[org] {
		return "", nil, ErrOrgDeleting
	}
	if have, ok := m.byOrg[org]; ok {
		return have, m.wrapped[have], nil
	}
	m.byOrg[org], m.wrapped[id] = id, wrapped
	return id, wrapped, nil
}

// deleteOrg removes org's key, as deleting the organization's data does.
func (m *memKeys) deleteOrg(org string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.wrapped, m.byOrg[org])
	delete(m.byOrg, org)
}

// clock is a fake time for the keys kept in memory.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func hostedSealer(t *testing.T, key string, keys OrgKeys) (*Sealer, *clock) {
	t.Helper()
	s, err := NewSealer(key)
	if err != nil {
		t.Fatal(err)
	}
	c := &clock{t: time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)}
	s.now = c.now
	s.UseOrgKeys(keys, true)
	return s, c
}

func TestSealOrgUsesTheOrganizationsOwnKey(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	keys := newMemKeys()
	s, _ := hostedSealer(t, testKey, keys)
	a, err := s.SealOrg(ctx, "Acme", "l-1", "acme-secret")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.SealOrg(ctx, "beta", "l-2", "beta-secret")
	if err != nil {
		t.Fatal(err)
	}
	if a[0] != orgSealVersion || CheckSealed(a) != nil || CheckSealed(b) != nil {
		t.Fatalf("not sealed with an organization's key: %x", a[:2])
	}
	if len(keys.byOrg) != 2 || keys.byOrg["acme"] == "" {
		t.Fatalf("keys made: %v, want one each for acme and beta (lower case)", keys.byOrg)
	}
	if bytes.Equal(a[1:1+KeyIDSize], b[1:1+KeyIDSize]) {
		t.Fatal("two organizations share a key")
	}
	// The same organization's next secret uses the same key.
	a2, _ := s.SealOrg(ctx, "ACME", "l-3", "x")
	if !bytes.Equal(a[1:1+KeyIDSize], a2[1:1+KeyIDSize]) || len(keys.byOrg) != 2 {
		t.Fatal("a second key was made for acme")
	}
	for _, c := range []struct {
		id     string
		sealed []byte
		want   string
	}{{"l-1", a, "acme-secret"}, {"l-2", b, "beta-secret"}} {
		if got, err := s.OpenContext(ctx, c.id, c.sealed); err != nil || got != c.want {
			t.Errorf("OpenContext(%s) = %q, %v", c.id, got, err)
		}
		if got, err := s.Open(c.id, c.sealed); err != nil || got != c.want {
			t.Errorf("Open(%s) = %q, %v", c.id, got, err)
		}
	}
	// Bound to the record: copied onto another record it doesn't open.
	if _, err := s.OpenContext(ctx, "l-2", a); !errors.Is(err, ErrCantOpen) {
		t.Errorf("acme's secret opened as l-2's: %v", err)
	}
	// Changed bytes don't open.
	bad := append([]byte(nil), a...)
	bad[len(bad)-1] ^= 1
	if _, err := s.OpenContext(ctx, "l-1", bad); !errors.Is(err, ErrCantOpen) {
		t.Errorf("a changed secret opened: %v", err)
	}
	// The wrapped key in the database isn't the key, nor holds it plainly.
	if w := keys.wrapped[keys.byOrg["acme"]]; len(w) != wrappedSize {
		t.Errorf("wrapped key is %d bytes", len(w))
	}
}

// Deleting an organization's key destroys its secrets on their own, on
// every server copy within OrgKeyCacheTime.
func TestDeletedOrgKeyDestroysOnlyItsSecrets(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	keys := newMemKeys()
	s, c := hostedSealer(t, testKey, keys)
	a, _ := s.SealOrg(ctx, "acme", "l-1", "acme-secret")
	b, _ := s.SealOrg(ctx, "beta", "l-2", "beta-secret")
	server := s.Seal("l-3", "server-secret")
	// Another copy, which never saw the keys.
	other, _ := hostedSealer(t, testKey, keys)
	keys.deleteOrg("acme")
	if _, err := other.OpenContext(ctx, "l-1", a); !errors.Is(err, ErrCantOpen) {
		t.Errorf("another copy opened a deleted organization's secret: %v", err)
	}
	c.add(OrgKeyCacheTime + time.Second)
	if _, err := s.OpenContext(ctx, "l-1", a); !errors.Is(err, ErrCantOpen) {
		t.Errorf("a deleted organization's secret still opens after the cache time: %v", err)
	}
	if got, err := s.OpenContext(ctx, "l-2", b); err != nil || got != "beta-secret" {
		t.Errorf("another organization's secret: %q, %v", got, err)
	}
	if got, err := s.OpenContext(ctx, "l-3", server); err != nil || got != "server-secret" {
		t.Errorf("a server secret: %q, %v", got, err)
	}
	// acme's next secret gets a new key.
	a2, err := s.SealOrg(ctx, "acme", "l-4", "new")
	if err != nil || bytes.Equal(a[1:1+KeyIDSize], a2[1:1+KeyIDSize]) {
		t.Fatalf("after deleting: %v, same key %v", err, bytes.Equal(a[1:1+KeyIDSize], a2[1:1+KeyIDSize]))
	}
}

// Without the database, nothing is sealed with another key (fail closed),
// and opening says the key couldn't be read rather than open anything.
func TestSealOrgFailsClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	keys := newMemKeys()
	s, c := hostedSealer(t, testKey, keys)
	sealed, _ := s.SealOrg(ctx, "acme", "l-1", "acme-secret")
	keys.fail = true
	c.add(OrgKeyCacheTime + time.Second)
	if got, err := s.SealOrg(ctx, "acme", "l-2", "x"); !errors.Is(err, ErrNoOrgKey) || got != nil {
		t.Errorf("SealOrg without the database = %x, %v; want ErrNoOrgKey", got, err)
	}
	if got, err := s.OpenContext(ctx, "l-1", sealed); err == nil || got != "" {
		t.Errorf("OpenContext without the database = %q, %v", got, err)
	}
	// A key wrapped by another server key is never used to seal, and says
	// so: not the database, so not "try again".
	keys.fail = false
	moved, _ := hostedSealer(t, otherKey, keys)
	if got, err := moved.SealOrg(ctx, "acme", "l-2", "x"); !errors.Is(err, ErrOrgKeyOtherServerKey) || errors.Is(err, ErrNoOrgKey) || got != nil {
		t.Errorf("sealed with a key wrapped by another server key: %x, %v", got, err)
	}
	if msg := ErrOrgKeyOtherServerKey.Error(); !strings.Contains(msg, "MERGEPACE_TOKEN_KEY") || strings.Contains(msg, "DATABASE_URL") {
		t.Errorf("the error should name MERGEPACE_TOKEN_KEY: %q", msg)
	}
	if _, err := moved.OpenContext(ctx, "l-1", sealed); !errors.Is(err, ErrCantOpen) {
		t.Errorf("opened with another server key: %v", err)
	}
}

// Not hosted, or no organization: the server key, as before.
func TestSealOrgServerKeyWhenNotHosted(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	keys := newMemKeys()
	s, _ := hostedSealer(t, testKey, keys)
	hosted, _ := s.SealOrg(ctx, "acme", "l-1", "secret")
	s.UseOrgKeys(keys, false)
	got, err := s.SealOrg(ctx, "acme", "l-2", "secret")
	if err != nil || got[0] != sealVersion || len(keys.byOrg) != 1 {
		t.Fatalf("not hosted: %x, %v, keys %v", got[:1], err, keys.byOrg)
	}
	// What was sealed while hosted still opens.
	if plain, err := s.OpenContext(ctx, "l-1", hosted); err != nil || plain != "secret" {
		t.Errorf("hosted secret after hosting stopped: %q, %v", plain, err)
	}
	s.UseOrgKeys(keys, true)
	if got, _ := s.SealOrg(ctx, " ", "l-3", "secret"); got[0] != sealVersion {
		t.Error("no organization: not the server key")
	}
	plain, err := NewSealer(testKey)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := plain.SealOrg(ctx, "acme", "l-4", "secret"); err != nil || got[0] != sealVersion || plain.PerOrg() {
		t.Errorf("no org keys: %x, %v", got[:1], err)
	}
	if _, err := plain.OpenContext(ctx, "l-1", hosted); !errors.Is(err, ErrCantOpen) {
		t.Errorf("opened an organization's secret without its keys: %v", err)
	}
}

// Rotating the server key re-wraps the keys; the secrets stay as they are.
func TestRewrapKey(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	keys := newMemKeys()
	old, _ := hostedSealer(t, testKey, keys)
	sealed, _ := old.SealOrg(ctx, "acme", "l-1", "acme-secret")
	next, _ := hostedSealer(t, otherKey, keys)
	id := keys.byOrg["acme"]
	third, _ := hostedSealer(t, "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff", keys)
	if _, err := third.RewrapKey(id, keys.wrapped[id], next); !errors.Is(err, ErrCantOpen) {
		t.Errorf("rewrapped from the wrong server key: %v", err)
	}
	w, err := old.RewrapKey(id, keys.wrapped[id], next)
	if err != nil || w == nil {
		t.Fatal(w, err)
	}
	// Already on the new server key: left as it is, so a rotation can run
	// again.
	if again, err := old.RewrapKey(id, w, next); err != nil || again != nil {
		t.Errorf("re-wrapping a key already on the new server key = %x, %v; want nil, nil", again, err)
	}
	if _, err := old.RewrapKey("zz", w, next); !errors.Is(err, ErrCantOpen) {
		t.Errorf("a bad ID: %v", err)
	}
	keys.wrapped[id] = w
	if got, err := next.OpenContext(ctx, "l-1", sealed); err != nil || got != "acme-secret" {
		t.Errorf("after rewrapping: %q, %v", got, err)
	}
}

// Two copies making acme's first key at once end up with one.
func TestSealOrgOneKeyAcrossCopies(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	keys := newMemKeys()
	a, _ := hostedSealer(t, testKey, keys)
	b, _ := hostedSealer(t, testKey, keys)
	var wg sync.WaitGroup
	got := make([][]byte, 2)
	for i, s := range []*Sealer{a, b} {
		wg.Go(func() { got[i], _ = s.SealOrg(ctx, "acme", "l-1", "x") })
	}
	wg.Wait()
	if len(keys.byOrg) != 1 || !bytes.Equal(got[0][1:1+KeyIDSize], got[1][1:1+KeyIDSize]) {
		t.Fatalf("keys %v", keys.byOrg)
	}
	for _, s := range []*Sealer{a, b} {
		for _, g := range got {
			if p, err := s.OpenContext(ctx, "l-1", g); err != nil || p != "x" {
				t.Errorf("%q, %v", p, err)
			}
		}
	}
}

// An opened key is kept in memory for OrgKeyCacheTime: opening reads
// nothing meanwhile, and sealing reads only the organization's key ID
// (TestSealOrgNeverUsesADeletedKey), never unwraps it again.
func TestOrgKeysKeptInMemory(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	keys := newMemKeys()
	s, c := hostedSealer(t, testKey, keys)
	sealed, _ := s.SealOrg(ctx, "acme", "l-1", "x")
	before := keys.reads
	for range 5 {
		if _, err := s.OpenContext(ctx, "l-1", sealed); err != nil {
			t.Fatal(err)
		}
	}
	if keys.reads != before {
		t.Errorf("%d reads opening within the cache time", keys.reads-before)
	}
	for range 5 {
		if _, err := s.SealOrg(ctx, "acme", "l-1", "x"); err != nil {
			t.Fatal(err)
		}
	}
	if keys.reads != before+5 {
		t.Errorf("%d reads for 5 seals; want 5", keys.reads-before)
	}
	c.add(OrgKeyCacheTime)
	if _, err := s.OpenContext(ctx, "l-1", sealed); err != nil || keys.reads != before+6 {
		t.Errorf("after the cache time: %v, %d reads", err, keys.reads-before)
	}
}

// Another server copy deleted the organization's data (its key) while
// this copy keeps the key in memory: nothing more is sealed with it here,
// whether a new key is made (the deletion finished) or none can be (it is
// still going on: ErrOrgDeleting, which callers treat as ErrNoOrgKey).
func TestSealOrgNeverUsesADeletedKey(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	keys := newMemKeys()
	s, _ := hostedSealer(t, testKey, keys)
	other, _ := hostedSealer(t, testKey, keys)
	old, err := s.SealOrg(ctx, "acme", "l-1", "x")
	if err != nil {
		t.Fatal(err)
	}
	// Deleting: the key is gone and no new one can be made.
	keys.deleteOrg("acme")
	keys.mu.Lock()
	keys.deleting = map[string]bool{"acme": true}
	keys.mu.Unlock()
	if b, err := s.SealOrg(ctx, "acme", "l-2", "y"); !errors.Is(err, ErrOrgDeleting) || !errors.Is(err, ErrNoOrgKey) || b != nil {
		t.Fatalf("sealing while the organization's data is deleted: %x, %v", b, err)
	}
	// What this copy still kept opens nothing more either.
	if _, err := s.OpenContext(ctx, "l-1", old); !errors.Is(err, ErrCantOpen) {
		t.Errorf("a secret on the deleted key opened: %v", err)
	}
	// Finished: the next secret gets a new key, which every copy opens.
	keys.mu.Lock()
	keys.deleting = nil
	keys.mu.Unlock()
	b, err := s.SealOrg(ctx, "acme", "l-3", "z")
	if err != nil || bytes.Equal(b[1:1+KeyIDSize], old[1:1+KeyIDSize]) {
		t.Fatalf("after the deletion: %v (the deleted key: %v)", err, err == nil && bytes.Equal(b[1:1+KeyIDSize], old[1:1+KeyIDSize]))
	}
	if got, err := other.OpenContext(ctx, "l-3", b); err != nil || got != "z" {
		t.Errorf("the new key on another copy: %q, %v", got, err)
	}
}

func TestCheckSealedOrgFormat(t *testing.T) {
	t.Parallel()
	if CheckSealed(append([]byte{orgSealVersion}, make([]byte, minOrgSealed-2)...)) == nil {
		t.Error("too short accepted")
	}
	if CheckSealed(append([]byte{orgSealVersion}, make([]byte, maxOrgSealed)...)) == nil {
		t.Error("too long accepted")
	}
	if CheckSealed(append([]byte{3}, make([]byte, minOrgSealed)...)) == nil {
		t.Error("an unknown version accepted")
	}
}
