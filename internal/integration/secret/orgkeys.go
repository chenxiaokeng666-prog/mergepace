package secret

// Per-organization keys (access design, "Secrets"; #983). On a hosted
// server each organization's secrets are sealed with a random key of its
// own, so deleting that key destroys the organization's secrets on their
// own. The keys are kept in the database wrapped (AES-256-GCM) by a
// wrapping key derived from MERGEPACE_TOKEN_KEY with HKDF and its own
// label, never by MERGEPACE_TOKEN_KEY itself; rotating the server key
// re-wraps only them (RewrapKey; the database side runs it under an
// advisory lock).
//
// A secret sealed with an organization's key carries the key's ID, so it
// opens with only the record's ID, wherever it is read. Secrets that belong
// to a person or to the server (sign-in tokens, the connector's grants,
// server connections) stay sealed with the server key (Seal), and so does
// everything on a server that isn't hosted.

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

// wrapLabel is the HKDF label of the key that wraps the organizations'
// keys: its own, so it is never the sealing key or MERGEPACE_TOKEN_KEY.
const wrapLabel = "mergepace organization key wrapping v1"

// orgSealVersion is the first byte of a secret sealed with an
// organization's key; the key's ID (KeyIDSize bytes) follows it.
const orgSealVersion = 2

// wrapVersion is the first byte of a wrapped organization key.
const wrapVersion = 1

// KeyIDSize is the size of an organization key's ID, in bytes; it is kept
// in hex (twice as many characters).
const KeyIDSize = 16

// orgKeySize is the size of an organization's key: AES-256.
const orgKeySize = 32

// The sizes of a secret sealed with an organization's key, and of a
// wrapped key: the version byte, the key's ID (sealed secrets only), the
// 12-byte nonce and the 16-byte tag around the secret or the key.
const (
	minOrgSealed = 1 + KeyIDSize + 12 + 16
	maxOrgSealed = minOrgSealed + MaxSecret
	wrappedSize  = 1 + 12 + orgKeySize + 16
)

// OrgKeyCacheTime is how long an opened organization key is kept in
// memory. A key deleted on another server copy stops opening here at the
// latest this long after; nothing is sealed with it here once it is gone
// (SealOrg reads the key's ID every time).
const OrgKeyCacheTime = time.Minute

// maxCachedKeys caps the organization keys kept in memory; past it the
// cache is emptied and filled again from the database.
const maxCachedKeys = 10_000

// orgKeyTimeout bounds reading a key for Open, which has no context.
const orgKeyTimeout = 10 * time.Second

// ErrNoOrgKey is returned by SealOrg when the organization's key can't be
// read or made (the database doesn't answer): nothing is sealed with
// another key instead.
var ErrNoOrgKey = errors.New("this organization's secrets can't be sealed now: its key can't be read from the database. Try again in a minute; if it keeps failing, check the database connection (DATABASE_URL)")

// ErrOrgKeyOtherServerKey is returned by SealOrg when the organization's
// key is in the database but was wrapped with another MERGEPACE_TOKEN_KEY
// (it changed, and the keys weren't re-wrapped): trying again doesn't
// help, and nothing is sealed with another key instead.
var ErrOrgKeyOtherServerKey = errors.New("this organization's secrets can't be sealed now: its key was made with another MERGEPACE_TOKEN_KEY than this server's. Whoever runs the server: put the previous MERGEPACE_TOKEN_KEY back until the organization keys are re-wrapped with the new one")

// ErrOrgDeleting is returned by SealOrg (and OrgKeys.AddOrgKey) while the
// organization's data is being deleted: no key is made for it then, so no
// secret saved meanwhile outlives the deletion. Callers that treat
// ErrNoOrgKey as "try again later" treat it so too (errors.Is).
var ErrOrgDeleting error = orgDeletingError{}

type orgDeletingError struct{}

func (orgDeletingError) Error() string {
	return "this organization's data is being deleted, so no secret can be saved for it now. Save it again once the deletion has finished"
}

// Is makes ErrOrgDeleting match ErrNoOrgKey too: nothing is sealed, and
// trying again later helps.
func (orgDeletingError) Is(target error) bool { return target == ErrNoOrgKey }

// OrgKeys keeps the organizations' keys, wrapped (the database's org_keys
// table). IDs are KeyIDSize bytes in lower-case hex; org is the
// organization's login in lower case.
type OrgKeys interface {
	// OrgKey returns org's key, its ID and the key wrapped; found is false
	// when org has none.
	OrgKey(ctx context.Context, org string) (id string, wrapped []byte, found bool, err error)
	// OrgKeyByID returns the wrapped key with ID id; found is false when
	// there's none (its organization's data was deleted).
	OrgKeyByID(ctx context.Context, id string) (wrapped []byte, found bool, err error)
	// AddOrgKey keeps org's new key id unless org has one already, and
	// returns the one org has now (the other one when two copies made one
	// at once). While org's data is being deleted it keeps nothing and
	// returns ErrOrgDeleting.
	AddOrgKey(ctx context.Context, org, id string, wrapped []byte) (gotID string, gotWrapped []byte, err error)
}

// orgKey is an opened organization key, kept in memory until until.
type orgKey struct {
	id    []byte // KeyIDSize bytes
	aead  cipher.AEAD
	until time.Time
}

// UseOrgKeys gives the sealer the organizations' keys. SealOrg seals with
// them only when perOrg is set (a hosted server); secrets sealed with them
// open either way, so a server that stops being hosted still opens them.
// Call it before the sealer is used.
func (s *Sealer) UseOrgKeys(keys OrgKeys, perOrg bool) {
	s.keys, s.perOrg = keys, perOrg
}

// PerOrg reports whether SealOrg seals with the organizations' keys.
func (s *Sealer) PerOrg() bool {
	return s.keys != nil && s.perOrg
}

// SealOrg seals plain, the secret of record id, which belongs to
// organization org (its login): with org's own key on a hosted server
// (made the first time), with the server key (Seal) otherwise, or when org
// is empty. When org's key can't be read or made it returns ErrNoOrgKey
// and nothing sealed: never the server key in its place, so deleting the
// organization's key always destroys its secrets.
func (s *Sealer) SealOrg(ctx context.Context, org, id, plain string) ([]byte, error) {
	org = strings.ToLower(strings.TrimSpace(org))
	if !s.PerOrg() || org == "" {
		return s.Seal(id, plain), nil
	}
	k, err := s.keyOf(ctx, org)
	if err != nil {
		return nil, err
	}
	n := k.aead.NonceSize()
	out := make([]byte, 1+KeyIDSize+n, 1+KeyIDSize+n+len(plain)+k.aead.Overhead())
	out[0] = orgSealVersion
	copy(out[1:], k.id)
	if _, err := rand.Read(out[1+KeyIDSize:]); err != nil {
		panic(err) // crypto/rand doesn't fail on supported systems
	}
	nonce := append([]byte(nil), out[1+KeyIDSize:]...)
	return k.aead.Seal(out, nonce, []byte(plain), orgAdditionalData(k.id, id)), nil
}

// OpenContext returns the plain secret of record id, sealed with the
// server key or with an organization's key (read with ctx). It returns
// ErrCantOpen when sealed was made with another key, for another record,
// was changed, or its organization's key was deleted; and the database's
// error when the key can't be read now.
func (s *Sealer) OpenContext(ctx context.Context, id string, sealed []byte) (string, error) {
	if len(sealed) == 0 || sealed[0] != orgSealVersion {
		return s.openServer(id, sealed)
	}
	if len(sealed) < minOrgSealed || s.keys == nil {
		return "", ErrCantOpen
	}
	kid := sealed[1 : 1+KeyIDSize]
	k, err := s.keyByID(ctx, kid)
	if err != nil {
		return "", err
	}
	n := k.aead.NonceSize()
	rest := sealed[1+KeyIDSize:]
	plain, err := k.aead.Open(nil, rest[:n], rest[n:], orgAdditionalData(kid, id))
	if err != nil {
		return "", ErrCantOpen
	}
	return string(plain), nil
}

// orgAdditionalData binds a secret sealed with an organization's key to
// the format's version, the key's ID and the record's ID.
func orgAdditionalData(kid []byte, id string) []byte {
	b := append([]byte{orgSealVersion}, kid...)
	return append(b, id...)
}

// keyOf returns org's key. Its ID is read from the database every time,
// so a key deleted on another server copy (its organization's data
// deleted) is never sealed with here, not even while it is kept in
// memory; only the opened key is kept (by ID), so it isn't unwrapped
// every time. With no key, one is made.
func (s *Sealer) keyOf(ctx context.Context, org string) (orgKey, error) {
	now := s.clock()
	hid, wrapped, found, err := s.keys.OrgKey(ctx, org)
	if err != nil {
		return orgKey{}, ErrNoOrgKey
	}
	s.mu.Lock()
	if old, ok := s.byOrg[org]; ok && (!found || old != hid) {
		// The key kept for org is gone (or replaced): it opens nothing
		// more here either.
		delete(s.byID, old)
		delete(s.byOrg, org)
	}
	if k, ok := s.byID[hid]; found && ok && now.Before(k.until) {
		s.byOrg[org] = hid
		s.mu.Unlock()
		return k, nil
	}
	s.mu.Unlock()
	if !found {
		kid := make([]byte, KeyIDSize)
		raw := make([]byte, orgKeySize)
		if _, err := rand.Read(kid); err != nil {
			panic(err)
		}
		if _, err := rand.Read(raw); err != nil {
			panic(err)
		}
		w := s.wrap(kid, raw)
		clear(raw)
		if hid, wrapped, err = s.keys.AddOrgKey(ctx, org, hex.EncodeToString(kid), w); err != nil {
			if errors.Is(err, ErrOrgDeleting) {
				return orgKey{}, ErrOrgDeleting
			}
			return orgKey{}, ErrNoOrgKey
		}
	}
	kid, err := hex.DecodeString(hid)
	if err != nil || len(kid) != KeyIDSize {
		return orgKey{}, ErrNoOrgKey
	}
	k, err := s.unwrapKey(kid, wrapped)
	if err != nil {
		// Wrapped with another server key: nothing sealed now could be
		// opened by the copies that read it, so nothing is. Not the
		// database: trying again doesn't help.
		return orgKey{}, ErrOrgKeyOtherServerKey
	}
	s.remember(org, hid, k, now)
	return k, nil
}

// keyByID returns the key with ID kid, from memory or the database:
// ErrCantOpen when there's none or it can't be unwrapped.
func (s *Sealer) keyByID(ctx context.Context, kid []byte) (orgKey, error) {
	now := s.clock()
	hid := hex.EncodeToString(kid)
	s.mu.Lock()
	k, ok := s.byID[hid]
	s.mu.Unlock()
	if ok && now.Before(k.until) {
		return k, nil
	}
	wrapped, found, err := s.keys.OrgKeyByID(ctx, hid)
	if err != nil {
		return orgKey{}, fmt.Errorf("reading the organization's key: %w", err)
	}
	if !found {
		s.forget(hid)
		return orgKey{}, ErrCantOpen
	}
	k, err = s.unwrapKey(append([]byte(nil), kid...), wrapped)
	if err != nil {
		return orgKey{}, ErrCantOpen
	}
	s.remember("", hid, k, now)
	return k, nil
}

// remember keeps k (of org, when known) in memory for OrgKeyCacheTime.
func (s *Sealer) remember(org, hid string, k orgKey, now time.Time) {
	k.until = now.Add(OrgKeyCacheTime)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.byID == nil || len(s.byID) >= maxCachedKeys {
		s.byID, s.byOrg = map[string]orgKey{}, map[string]string{}
	}
	s.byID[hid] = k
	if org != "" {
		s.byOrg[org] = hid
	}
}

// forget drops the key with ID hid from memory: it is gone from the
// database, so nothing is sealed with it here any more.
func (s *Sealer) forget(hid string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.byID, hid)
	for org, id := range s.byOrg {
		if id == hid {
			delete(s.byOrg, org)
		}
	}
}

// clock is the sealer's time (tests set now).
func (s *Sealer) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// wrapAD binds a wrapped key to its ID, so it can't be moved to another
// key's row.
func wrapAD(kid []byte) []byte {
	return append([]byte("mergepace organization key v1 "), kid...)
}

// wrap wraps the organization key raw of ID kid with the wrapping key.
func (s *Sealer) wrap(kid, raw []byte) []byte {
	n := s.wrapper.NonceSize()
	out := make([]byte, 1+n, wrappedSize)
	out[0] = wrapVersion
	if _, err := rand.Read(out[1:]); err != nil {
		panic(err)
	}
	nonce := append([]byte(nil), out[1:]...)
	return s.wrapper.Seal(out, nonce, raw, wrapAD(kid))
}

// unwrap returns the organization key of ID kid from wrapped, wrapped
// with the current server key only.
func (s *Sealer) unwrap(kid, wrapped []byte) ([]byte, error) {
	return unwrapWith(s.wrapper, kid, wrapped)
}

// unwrapAny returns the organization key of ID kid from wrapped, wrapped
// with the current server key or else the previous one (WithOld).
func (s *Sealer) unwrapAny(kid, wrapped []byte) ([]byte, error) {
	raw, err := s.unwrap(kid, wrapped)
	if err != nil && s.oldWrapper != nil {
		raw, err = unwrapWith(s.oldWrapper, kid, wrapped)
	}
	return raw, err
}

// unwrapWith returns the organization key of ID kid from wrapped, with the
// wrapping key wrapper.
func unwrapWith(wrapper cipher.AEAD, kid, wrapped []byte) ([]byte, error) {
	n := wrapper.NonceSize()
	if len(wrapped) != wrappedSize || wrapped[0] != wrapVersion {
		return nil, ErrCantOpen
	}
	raw, err := wrapper.Open(nil, wrapped[1:1+n], wrapped[1+n:], wrapAD(kid))
	if err != nil {
		return nil, ErrCantOpen
	}
	return raw, nil
}

// unwrapKey opens the organization key of ID kid for sealing and opening,
// wrapped with the current server key or the previous one: the key itself
// is the same either way, so secrets sealed with it open, and SealOrg
// seals with it, while it waits to be re-wrapped (RewrapKey).
func (s *Sealer) unwrapKey(kid, wrapped []byte) (orgKey, error) {
	raw, err := s.unwrapAny(kid, wrapped)
	if err != nil {
		return orgKey{}, err
	}
	defer clear(raw)
	block, err := aes.NewCipher(raw)
	if err != nil {
		return orgKey{}, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return orgKey{}, err
	}
	return orgKey{id: kid, aead: aead}, nil
}

// RewrapKey re-wraps the organization key id (hex), wrapped with this
// sealer's server key (current or previous, WithOld), with to's current
// one: the step of rotating MERGEPACE_TOKEN_KEY that keeps every
// organization's secrets opening. A sealer with the new key and the old
// one (WithOld) passes itself as to. Only the key changes; the secrets
// sealed with it stay as they are. A key to's current server key already
// opens is left as it is (nil, nil), so a rotation can be run again until
// none is left on the old key (one a copy still on the old key added
// meanwhile). It returns ErrCantOpen when no server key opens wrapped (or
// it is damaged).
func (s *Sealer) RewrapKey(id string, wrapped []byte, to *Sealer) ([]byte, error) {
	kid, err := hex.DecodeString(id)
	if err != nil || len(kid) != KeyIDSize {
		return nil, ErrCantOpen
	}
	if done, err := to.unwrap(kid, wrapped); err == nil {
		clear(done)
		return nil, nil
	}
	raw, err := s.unwrapAny(kid, wrapped)
	if err != nil {
		return nil, err
	}
	defer clear(raw)
	return to.wrap(kid, raw), nil
}

// newWrapper derives the wrapping key from MERGEPACE_TOKEN_KEY's bytes
// with HKDF (SHA-256) and its own label.
func newWrapper(root []byte) (cipher.AEAD, error) {
	key, err := hkdf.Key(sha256.New, root, nil, wrapLabel, 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}
