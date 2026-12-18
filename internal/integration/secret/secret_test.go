package secret

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
)

const (
	testKey  = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	otherKey = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
)

// sealedBefore was sealed by launcher.Sealer before it moved here (key
// testKey, launcher ID l-0a1b2c3d4e5f, secret "s3cret-token-value"). It
// must keep opening: every stored launcher secret was sealed that way.
const sealedBefore = "016bdfa45e709ecdc581625b89f6d7f116840a5da74f84545105e261377b2bf66d3bb3c53cdab73315b5bb333071ab"

func TestOpensSecretsSealedBeforeTheMove(t *testing.T) {
	s, err := NewSealer(testKey)
	if err != nil {
		t.Fatal(err)
	}
	sealed, _ := hex.DecodeString(sealedBefore)
	if err := CheckSealed(sealed); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Open("l-0a1b2c3d4e5f", sealed); err != nil || got != "s3cret-token-value" {
		t.Fatalf("Open = %q, %v", got, err)
	}
}

func TestSealAndOpen(t *testing.T) {
	s, err := NewSealer(testKey)
	if err != nil {
		t.Fatal(err)
	}
	for _, plain := range []string{"x", "s3cret-token-value", strings.Repeat("é", 2000)} {
		sealed := s.Seal("l-0a1b2c3d4e5f", plain)
		// Only for 8 bytes or more: a shorter plain text can turn up in the
		// random nonce by chance.
		if len(plain) >= 8 && bytes.Contains(sealed, []byte(plain)) {
			t.Fatalf("sealed secret contains the plain one")
		}
		if err := CheckSealed(sealed); err != nil {
			t.Fatalf("CheckSealed(Seal(%.10q)): %v", plain, err)
		}
		got, err := s.Open("l-0a1b2c3d4e5f", sealed)
		if err != nil || got != plain {
			t.Fatalf("Open(Seal(%.10q)) = %.10q, %v", plain, got, err)
		}
	}
	// A random nonce: sealing twice gives two different results.
	if bytes.Equal(s.Seal("l-1", "same"), s.Seal("l-1", "same")) {
		t.Fatal("sealing the same secret twice gave the same bytes")
	}
	// The same key in its text form works too, like agenttoken.NewSigner.
	if _, err := NewSealer("a text key that is long enough to be accepted"); err != nil {
		t.Fatalf("text key: %v", err)
	}
}

func TestOpenRefusesTamperedOrWrongKey(t *testing.T) {
	s, _ := NewSealer(testKey)
	other, _ := NewSealer(otherKey)
	sealed := s.Seal("l-0a1b2c3d4e5f", "s3cret-token-value")

	if _, err := other.Open("l-0a1b2c3d4e5f", sealed); !errors.Is(err, ErrCantOpen) {
		t.Fatalf("wrong key: %v, want ErrCantOpen", err)
	}
	if !strings.Contains(ErrCantOpen.Error(), "MERGEPACE_TOKEN_KEY") || !strings.Contains(ErrCantOpen.Error(), "paste") {
		t.Fatalf("the error should say what changed and what to do: %v", ErrCantOpen)
	}
	for i := range sealed {
		bad := bytes.Clone(sealed)
		bad[i] ^= 0x01
		if _, err := s.Open("l-0a1b2c3d4e5f", bad); !errors.Is(err, ErrCantOpen) {
			t.Fatalf("byte %d changed: %v, want ErrCantOpen", i, err)
		}
	}
	for _, bad := range [][]byte{nil, {}, {sealVersion}, sealed[:len(sealed)-1]} {
		if _, err := s.Open("l-0a1b2c3d4e5f", bad); !errors.Is(err, ErrCantOpen) {
			t.Fatalf("short sealed secret (%d bytes): %v", len(bad), err)
		}
	}
	// A sealed secret copied onto another record doesn't open.
	if _, err := s.Open("l-ffffffffffff", sealed); !errors.Is(err, ErrCantOpen) {
		t.Fatalf("another record's ID: %v, want ErrCantOpen", err)
	}
}

// The additional data is the version byte, then the record ID: a sealed
// secret made by hand that way opens.
func TestSealFormat(t *testing.T) {
	s, _ := NewSealer(testKey)
	nonce := bytes.Repeat([]byte{7}, 12)
	ad := append([]byte{sealVersion}, "l-0a1b2c3d4e5f"...)
	sealed := append([]byte{sealVersion}, nonce...)
	sealed = s.aead.Seal(sealed, nonce, []byte("s3cret-token-value"), ad)
	if got, err := s.Open("l-0a1b2c3d4e5f", sealed); err != nil || got != "s3cret-token-value" {
		t.Fatalf("Open = %q, %v", got, err)
	}
}

func TestCheckSealed(t *testing.T) {
	s, _ := NewSealer(testKey)
	good := s.Seal("l-1", "s3cret-token-value")
	if err := CheckSealed(good); err != nil {
		t.Fatal(err)
	}
	wrongVersion := bytes.Clone(good)
	wrongVersion[0] = orgSealVersion + 1 // 1 is the server key's, 2 an organization's
	for name, b := range map[string][]byte{
		"empty":         nil,
		"too short":     good[:minSealed-1],
		"too long":      make([]byte, maxSealed+1),
		"wrong version": wrongVersion,
	} {
		if err := CheckSealed(b); err == nil || !strings.Contains(err.Error(), "seal") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := CheckSealed(s.Seal("l-1", strings.Repeat("a", MaxSecret))); err != nil {
		t.Errorf("the longest secret: %v", err)
	}
}

func TestNewSealerRefusesWeakKeys(t *testing.T) {
	for _, k := range []string{"", "short", strings.Repeat("a", 64)} {
		if _, err := NewSealer(k); err == nil {
			t.Errorf("NewSealer(%q) accepted a weak key", k)
		}
	}
}

func TestSealerKeyIsItsOwn(t *testing.T) {
	// The sealing key is derived for sealing only: a sealer using the raw
	// MERGEPACE_TOKEN_KEY bytes can't open a sealed secret.
	s, _ := NewSealer(testKey)
	raw, _ := hex.DecodeString(testKey)
	block, _ := aes.NewCipher(raw)
	aead, _ := cipher.NewGCM(block)
	if _, err := (&Sealer{aead: aead}).Open("l-1", s.Seal("l-1", "x")); !errors.Is(err, ErrCantOpen) {
		t.Fatalf("opened with the raw key: %v", err)
	}
}
