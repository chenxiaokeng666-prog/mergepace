package secret

import (
	"context"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
)

// thirdKey is neither testKey nor otherKey.
const thirdKey = "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"

// rotating returns a sealer with current key cur and previous key old.
func rotating(t *testing.T, cur, old string) *Sealer {
	t.Helper()
	s, err := NewSealer(cur)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.WithOld(old); err != nil {
		t.Fatal(err)
	}
	return s
}

// A value sealed with key A opens on a sealer with current B and old A;
// what that sealer seals opens without A.
func TestWithOldOpensValuesSealedWithTheOldKey(t *testing.T) {
	t.Parallel()
	a, _ := NewSealer(testKey)
	sealed := a.Seal("l-1", "old-secret")
	s := rotating(t, otherKey, testKey)
	if got, err := s.Open("l-1", sealed); err != nil || got != "old-secret" {
		t.Fatalf("Open(sealed with the old key) = %q, %v", got, err)
	}
	if !s.SealedWithOld("l-1", sealed) {
		t.Error("SealedWithOld = false for a value sealed with the old key")
	}
	// Still bound to its record.
	if _, err := s.Open("l-2", sealed); !errors.Is(err, ErrCantOpen) {
		t.Errorf("opened as another record's: %v", err)
	}
	if s.SealedWithOld("l-2", sealed) {
		t.Error("SealedWithOld = true for another record's ID")
	}

	resealed := s.Seal("l-1", "old-secret")
	if s.SealedWithOld("l-1", resealed) {
		t.Error("SealedWithOld = true for a value sealed with the current key")
	}
	b, _ := NewSealer(otherKey) // the old key removed
	if got, err := b.Open("l-1", resealed); err != nil || got != "old-secret" {
		t.Fatalf("a new seal doesn't open without the old key: %q, %v", got, err)
	}
	if _, err := a.Open("l-1", resealed); !errors.Is(err, ErrCantOpen) {
		t.Errorf("a new seal opens with the old key: it was sealed with it: %v", err)
	}
	// Without the old key the old value fails closed, as today.
	if _, err := b.Open("l-1", sealed); err != ErrCantOpen {
		t.Errorf("without the old key: %v, want ErrCantOpen", err)
	}
	if b.SealedWithOld("l-1", sealed) {
		t.Error("SealedWithOld = true on a sealer with no old key")
	}
}

// A wrong old key, or none, fails closed with today's error, which says
// nothing about the keys.
func TestWithOldWrongKeyFailsClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	keys := newMemKeys()
	a, _ := hostedSealer(t, testKey, keys)
	sealed := a.Seal("l-1", "old-secret")
	orgSealed, err := a.SealOrg(ctx, "acme", "l-2", "acme-secret")
	if err != nil {
		t.Fatal(err)
	}
	none, _ := hostedSealer(t, otherKey, keys)
	wrong, _ := hostedSealer(t, otherKey, keys)
	if err := wrong.WithOld(thirdKey); err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]*Sealer{"no old key": none, "wrong old key": wrong} {
		if _, err := s.Open("l-1", sealed); err != ErrCantOpen {
			t.Errorf("%s: Open = %v, want ErrCantOpen", name, err)
		}
		if _, err := s.OpenContext(ctx, "l-2", orgSealed); err != ErrCantOpen {
			t.Errorf("%s: OpenContext(organization's) = %v, want ErrCantOpen", name, err)
		}
		if _, err := s.SealOrg(ctx, "acme", "l-3", "x"); err != ErrOrgKeyOtherServerKey {
			t.Errorf("%s: SealOrg = %v, want ErrOrgKeyOtherServerKey", name, err)
		}
		if s.SealedWithOld("l-1", sealed) {
			t.Errorf("%s: SealedWithOld = true", name)
		}
		id := keys.byOrg["acme"]
		if w, err := s.RewrapKey(id, keys.wrapped[id], s); err != ErrCantOpen || w != nil {
			t.Errorf("%s: RewrapKey = %x, %v, want ErrCantOpen", name, w, err)
		}
	}
	for _, k := range []string{testKey, otherKey, thirdKey} {
		if strings.Contains(ErrCantOpen.Error(), k) {
			t.Fatal("the error holds a key")
		}
	}
}

// WithOld checks the key as NewSealer does, and its error never holds it.
func TestWithOldChecksTheKey(t *testing.T) {
	t.Parallel()
	s, _ := NewSealer(testKey)
	for _, bad := range []string{"", "too short", strings.Repeat("a", 64)} {
		err := s.WithOld(bad)
		if err == nil {
			t.Errorf("WithOld(%q) accepted", bad)
			continue
		}
		if bad != "" && strings.Contains(err.Error(), bad) {
			t.Errorf("the error holds the key: %v", err)
		}
		if !strings.Contains(err.Error(), "previous") || !strings.Contains(err.Error(), "openssl rand -hex 32") {
			t.Errorf("the error should say which key and how to make one: %v", err)
		}
	}
	// A refused key changes nothing: the sealer still has no old key.
	a, _ := NewSealer(otherKey)
	if _, err := s.Open("l-1", a.Seal("l-1", "x")); err != ErrCantOpen {
		t.Errorf("after a refused old key: %v", err)
	}
	if err := s.WithOld("a text key that is long enough to be accepted"); err != nil {
		t.Errorf("text key: %v", err)
	}
}

// An organization key wrapped with key A opens on a sealer with current B
// and old A: its secrets open, SealOrg keeps using it, and RewrapKey moves
// it to B so it opens without A.
func TestWithOldOrganizationKeys(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	keys := newMemKeys()
	a, _ := hostedSealer(t, testKey, keys)
	sealed, err := a.SealOrg(ctx, "acme", "l-1", "acme-secret")
	if err != nil {
		t.Fatal(err)
	}
	id := keys.byOrg["acme"]
	onA := keys.wrapped[id]

	s, _ := hostedSealer(t, otherKey, keys)
	if err := s.WithOld(testKey); err != nil {
		t.Fatal(err)
	}
	if got, err := s.OpenContext(ctx, "l-1", sealed); err != nil || got != "acme-secret" {
		t.Fatalf("OpenContext(organization key on the old key) = %q, %v", got, err)
	}
	// The value is sealed with the organization's key, not a server key:
	// only the key is re-wrapped.
	if s.SealedWithOld("l-1", sealed) {
		t.Error("SealedWithOld = true for a secret sealed with an organization's key")
	}
	again, err := s.SealOrg(ctx, "acme", "l-2", "acme-2")
	if err != nil {
		t.Fatalf("SealOrg with the key on the old server key: %v", err)
	}
	// A new organization's key is wrapped with the current key only.
	if _, err := s.SealOrg(ctx, "beta", "l-3", "beta-secret"); err != nil {
		t.Fatal(err)
	}
	betaID := keys.byOrg["beta"]
	if _, err := s.unwrap(mustHex(t, betaID), keys.wrapped[betaID]); err != nil {
		t.Errorf("a new organization key isn't wrapped with the current key: %v", err)
	}
	if _, err := a.unwrap(mustHex(t, betaID), keys.wrapped[betaID]); err == nil {
		t.Error("a new organization key is wrapped with the old key")
	}

	// The sealer re-wraps with itself as the target.
	w, err := s.RewrapKey(id, onA, s)
	if err != nil || w == nil {
		t.Fatalf("RewrapKey = %x, %v", w, err)
	}
	if rw, err := s.RewrapKey(id, w, s); err != nil || rw != nil {
		t.Errorf("re-wrapping a key already on the current key = %x, %v; want nil, nil", rw, err)
	}
	keys.wrapped[id] = w
	b, _ := hostedSealer(t, otherKey, keys) // the old key removed
	for rec, want := range map[string]string{"l-1": "acme-secret", "l-2": "acme-2"} {
		in := sealed
		if rec == "l-2" {
			in = again
		}
		if got, err := b.OpenContext(ctx, rec, in); err != nil || got != want {
			t.Errorf("after re-wrapping, without the old key: OpenContext(%s) = %q, %v", rec, got, err)
		}
	}
}

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
