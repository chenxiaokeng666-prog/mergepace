// Package secret seals the secrets integrations keep (a launcher's token
// or signing secret, and every later integration's) with AES-256-GCM under
// a key derived from MERGEPACE_TOKEN_KEY, or on a hosted server under the
// organization's own key (orgkeys.go), and opens them again. Only the
// sealed bytes are ever stored. While MERGEPACE_TOKEN_KEY is being
// rotated the sealer also knows the previous key (WithOld): it opens what
// that key sealed, and seals only with the current one.
//
// The key derivation and the sealed format are the ones launchers used
// before this package existed, so every stored secret still opens.
package secret

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
)

// sealLabel is the purpose the sealing key is derived for, so the same
// MERGEPACE_TOKEN_KEY can't be used to open anything else (or to forge
// access keys with this key). It keeps its first name: changing it would
// leave every stored secret unopenable.
const sealLabel = "mergepace launcher secrets v1"

// sealVersion is the first byte of every sealed secret, so the format can
// change later without guessing.
const sealVersion = 1

// MaxSecret is the longest secret accepted, in bytes.
const MaxSecret = 4096

// The sizes of a sealed secret: the version byte, the 12-byte nonce and
// the 16-byte tag of AES-GCM around the secret itself.
const (
	minSealed = 1 + 12 + 16
	maxSealed = minSealed + MaxSecret
)

// ErrCantOpen is returned when a sealed secret can't be opened.
var ErrCantOpen = errors.New("a saved secret can't be opened: MERGEPACE_TOKEN_KEY changed since it was saved, or the stored secret is damaged; paste the secret again")

// Sealer seals secrets with AES-256-GCM and opens them again. It is safe
// for concurrent use, once UseOrgKeys (if needed) is called.
type Sealer struct {
	aead cipher.AEAD
	// wrapper wraps the organizations' keys (orgkeys.go).
	wrapper cipher.AEAD
	// oldAEAD and oldWrapper are the previous MERGEPACE_TOKEN_KEY's
	// (WithOld; nil: none): they only open and unwrap, never seal or wrap.
	oldAEAD, oldWrapper cipher.AEAD
	// keys keeps the organizations' keys (nil: none); perOrg seals with
	// them (a hosted server).
	keys   OrgKeys
	perOrg bool
	// now is the clock of the keys kept in memory (nil: time.Now).
	now func() time.Time

	mu    sync.Mutex
	byID  map[string]orgKey // hex ID: opened organization keys
	byOrg map[string]string // organization: its key's hex ID
}

// NewSealer takes MERGEPACE_TOKEN_KEY in the forms agenttoken.NewSigner
// accepts and derives its own key from it.
func NewSealer(key string) (*Sealer, error) {
	aead, wrapper, err := serverKeys(key)
	if err != nil {
		return nil, err
	}
	return &Sealer{aead: aead, wrapper: wrapper}, nil
}

// WithOld gives the sealer the previous MERGEPACE_TOKEN_KEY (in the forms
// NewSealer accepts), while the server key is being rotated: Open,
// OpenContext and the organizations' keys try the current key first, then
// this one; Seal, SealOrg and new organization keys always use the current
// key. SealedWithOld says what still needs sealing again. Call it before
// the sealer is used. The error never holds the key.
func (s *Sealer) WithOld(key string) error {
	aead, wrapper, err := serverKeys(key)
	if err != nil {
		return fmt.Errorf("the previous key: %w", err)
	}
	s.oldAEAD, s.oldWrapper = aead, wrapper
	return nil
}

// serverKeys derives the sealing key and the wrapping key from
// MERGEPACE_TOKEN_KEY.
func serverKeys(key string) (aead, wrapper cipher.AEAD, err error) {
	root, err := agenttoken.ParseKey(key)
	if err != nil {
		return nil, nil, err
	}
	block, err := aes.NewCipher(agenttoken.DeriveKey(root, sealLabel)) // 32 bytes: AES-256
	if err != nil {
		return nil, nil, err
	}
	if aead, err = cipher.NewGCM(block); err != nil {
		return nil, nil, err
	}
	if wrapper, err = newWrapper(root); err != nil {
		return nil, nil, err
	}
	return aead, wrapper, nil
}

// Seal returns the secret plain of the record id (a launcher's ID, or
// another integration's), sealed with a new random nonce: the version
// byte, the nonce, then the encrypted secret and its tag. The version byte
// and id are bound to it as additional data, so a sealed secret copied
// onto another record won't open. IDs must be unique across every kind of
// record that keeps a sealed secret (launcher IDs start with "l-").
func (s *Sealer) Seal(id, plain string) []byte {
	n := s.aead.NonceSize()
	out := make([]byte, 1+n, 1+n+len(plain)+s.aead.Overhead())
	out[0] = sealVersion
	if _, err := rand.Read(out[1:]); err != nil {
		panic(err) // crypto/rand doesn't fail on supported systems
	}
	// The nonce is copied: the cipher.AEAD docs don't allow the output to
	// overlap the nonce or the additional data.
	nonce := append([]byte(nil), out[1:]...)
	return s.aead.Seal(out, nonce, []byte(plain), additionalData(id))
}

// Open returns the plain secret of record id, or ErrCantOpen when sealed
// was made with another key, for another record, or was changed. A secret
// sealed with an organization's key reads the key within orgKeyTimeout
// (OpenContext takes a context instead).
func (s *Sealer) Open(id string, sealed []byte) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), orgKeyTimeout)
	defer cancel()
	return s.OpenContext(ctx, id, sealed)
}

// openServer opens a secret sealed with the server key (Seal): the
// current one, then the previous one (WithOld).
func (s *Sealer) openServer(id string, sealed []byte) (string, error) {
	if plain, err := openWith(s.aead, id, sealed); err == nil {
		return plain, nil
	}
	if s.oldAEAD != nil {
		if plain, err := openWith(s.oldAEAD, id, sealed); err == nil {
			return plain, nil
		}
	}
	return "", ErrCantOpen
}

// openWith opens a secret sealed by Seal with the sealing key aead.
func openWith(aead cipher.AEAD, id string, sealed []byte) (string, error) {
	n := aead.NonceSize()
	if len(sealed) < 1+n+aead.Overhead() || sealed[0] != sealVersion {
		return "", ErrCantOpen
	}
	plain, err := aead.Open(nil, sealed[1:1+n], sealed[1+n:], additionalData(id))
	if err != nil {
		return "", ErrCantOpen
	}
	return string(plain), nil
}

// SealedWithOld reports whether sealed, the secret of record id, opens
// only with the previous server key (WithOld), so it needs sealing again
// with the current one. It is false for a secret the current key opens,
// one no key opens, and one sealed with an organization's key: that one
// stays as it is, and only its organization's key is re-wrapped
// (RewrapKey).
func (s *Sealer) SealedWithOld(id string, sealed []byte) bool {
	if s.oldAEAD == nil || len(sealed) == 0 || sealed[0] != sealVersion {
		return false
	}
	if _, err := openWith(s.aead, id, sealed); err == nil {
		return false
	}
	_, err := openWith(s.oldAEAD, id, sealed)
	return err == nil
}

// additionalData is what a sealed secret is bound to besides the key: the
// format's version and the record's ID. It is a new slice every time.
func additionalData(id string) []byte {
	return append([]byte{sealVersion}, id...)
}

// CheckSealed says whether sealed has the size and the version byte of a
// sealed secret (with the server key or an organization's), without
// opening it (which needs the key).
func CheckSealed(sealed []byte) error {
	switch {
	case len(sealed) == 0:
		return errors.New("the secret isn't sealed; seal it with secret.Sealer before saving")
	case sealed[0] == orgSealVersion:
		if len(sealed) < minOrgSealed || len(sealed) > maxOrgSealed {
			return fmt.Errorf("the sealed secret is %d bytes, not %d to %d; seal the secret again with secret.Sealer", len(sealed), minOrgSealed, maxOrgSealed)
		}
		return nil
	case len(sealed) < minSealed || len(sealed) > maxSealed:
		return fmt.Errorf("the sealed secret is %d bytes, not %d to %d; seal the secret again with secret.Sealer", len(sealed), minSealed, maxSealed)
	case sealed[0] != sealVersion:
		return fmt.Errorf("the sealed secret has format version %d, not %d; seal the secret again with secret.Sealer", sealed[0], sealVersion)
	}
	return nil
}
