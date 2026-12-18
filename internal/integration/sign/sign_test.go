package sign

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
	"time"
)

var (
	secret  = []byte("s3cret")
	payload = []byte(`{"repo":"acme/app"}`)
)

// Sign is "sha256=" and the plain hex HMAC-SHA256 of the exact bytes, so
// any receiver can check it with its language's standard library.
func TestSignIsThePlainHMAC(t *testing.T) {
	m := hmac.New(sha256.New, secret)
	m.Write(payload)
	if want := "sha256=" + hex.EncodeToString(m.Sum(nil)); Sign(secret, payload) != want {
		t.Fatalf("Sign = %s, want %s", Sign(secret, payload), want)
	}
}

func TestVerify(t *testing.T) {
	sig := Sign(secret, payload)
	if !Verify(secret, payload, sig) {
		t.Fatal("own signature refused")
	}
	if !Verify(secret, payload, "sha256="+strings.ToUpper(strings.TrimPrefix(sig, "sha256="))) {
		t.Fatal("upper-case hex refused")
	}
	for name, c := range map[string]struct {
		secret, payload []byte
		sig             string
	}{
		"other secret":    {[]byte("other"), payload, sig},
		"empty secret":    {nil, payload, Sign(nil, payload)},
		"changed payload": {secret, []byte(`{"repo":"acme/apq"}`), sig},
		"no prefix":       {secret, payload, strings.TrimPrefix(sig, "sha256=")},
		"other prefix":    {secret, payload, "sha1=" + strings.TrimPrefix(sig, "sha256=")},
		"not hex":         {secret, payload, "sha256=zz"},
		"cut short":       {secret, payload, sig[:len(sig)-2]},
		"empty":           {secret, payload, ""},
	} {
		if Verify(c.secret, c.payload, c.sig) {
			t.Errorf("%s: verified", name)
		}
	}
}

func TestSignAtAndVerifyAt(t *testing.T) {
	at := time.Date(2026, 11, 1, 16, 0, 0, 0, time.UTC)
	sig, ts := SignAt(secret, payload, at)
	if ts != "1793548800" {
		t.Fatalf("timestamp %q", ts)
	}
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(ts + "."))
	m.Write(payload)
	if want := "sha256=" + hex.EncodeToString(m.Sum(nil)); sig != want {
		t.Fatalf("SignAt = %s, want the HMAC of timestamp \".\" payload", sig)
	}
	if sig == Sign(secret, payload) {
		t.Fatal("a timestamped signature equals the plain one")
	}
	window := 5 * time.Minute
	for name, c := range map[string]struct {
		sig, ts string
		now     time.Time
		payload []byte
		want    error
	}{
		"just sent":              {sig, ts, at, payload, nil},
		"at the window's end":    {sig, ts, at.Add(window), payload, nil},
		"sender clock ahead":     {sig, ts, at.Add(-window), payload, nil},
		"too old (replay)":       {sig, ts, at.Add(window + time.Second), payload, ErrOutsideWindow},
		"too far ahead":          {sig, ts, at.Add(-window - time.Second), payload, ErrOutsideWindow},
		"timestamp changed":      {sig, "1793548801", at, payload, ErrBadSignature},
		"timestamp not a number": {sig, "soon", at, payload, ErrBadSignature},
		"timestamp padded":       {sig, "01793548800", at, payload, ErrBadSignature},
		"payload changed":        {sig, ts, at, []byte("{}"), ErrBadSignature},
		"plain signature":        {Sign(secret, payload), ts, at, payload, ErrBadSignature},
	} {
		if err := VerifyAt(secret, c.payload, c.sig, c.ts, c.now, window); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	if err := VerifyAt(secret, payload, sig, ts, at, 0); !errors.Is(err, ErrOutsideWindow) {
		t.Errorf("no window: %v", err)
	}
	if err := VerifyAt(nil, payload, sig, ts, at, window); !errors.Is(err, ErrBadSignature) {
		t.Errorf("empty secret: %v", err)
	}
}

// Timestamps far in the past or future are signed correctly but refused
// by the window, without overflowing or panicking.
func TestVerifyAtExtremeTimestamps(t *testing.T) {
	now := time.Date(2026, 11, 1, 16, 0, 0, 0, time.UTC)
	for _, ts := range []string{
		"0", "-1", "-62135596800", "253402300800",
		"9223372036854775807", "-9223372036854775808",
	} {
		m := hmac.New(sha256.New, secret)
		m.Write([]byte(ts + "."))
		m.Write(payload)
		sig := "sha256=" + hex.EncodeToString(m.Sum(nil))
		if err := VerifyAt(secret, payload, sig, ts, now, 5*time.Minute); !errors.Is(err, ErrOutsideWindow) {
			t.Errorf("timestamp %s: %v, want ErrOutsideWindow", ts, err)
		}
	}
	for _, ts := range []string{"9223372036854775808", "-9223372036854775809", "+1793548800"} {
		if err := VerifyAt(secret, payload, "sha256=00", ts, now, 5*time.Minute); !errors.Is(err, ErrBadSignature) {
			t.Errorf("timestamp %s: %v, want ErrBadSignature", ts, err)
		}
	}
}

// Huge and negative timestamps are refused, even when correctly signed:
// they are outside any window and must not overflow the time arithmetic.
func TestVerifyAtRefusesHugeAndNegativeTimestamps(t *testing.T) {
	now := time.Date(2026, 11, 1, 16, 0, 0, 0, time.UTC)
	// A correct signature over each, so only the time can refuse it: a
	// time that parses is outside the window, one that doesn't parse (past
	// int64) is refused as a bad signature, as any unreadable time is.
	for _, tc := range []struct {
		ts   string
		want error
	}{
		{"-1", ErrOutsideWindow},
		{"-9223372036854775808", ErrOutsideWindow},
		{"9223372036854775807", ErrOutsideWindow},
		{"99999999999999999999", ErrBadSignature},
	} {
		m := hmac.New(sha256.New, secret)
		m.Write([]byte(tc.ts + "."))
		m.Write(payload)
		sig := "sha256=" + hex.EncodeToString(m.Sum(nil))
		if err := VerifyAt(secret, payload, sig, tc.ts, now, 5*time.Minute); !errors.Is(err, tc.want) {
			t.Errorf("timestamp %s: got %v, want %v", tc.ts, err, tc.want)
		}
	}
}

func TestTokenEqual(t *testing.T) {
	t.Parallel()
	want := []byte("hook-token-1")
	if !TokenEqual(want, []byte("hook-token-1")) {
		t.Fatal("the right token refused")
	}
	for name, c := range map[string]struct{ want, got []byte }{
		"wrong token":       {want, []byte("hook-token-2")},
		"missing token":     {want, nil},
		"empty token":       {want, []byte{}},
		"prefix only":       {want, []byte("hook-token")},
		"longer":            {want, []byte("hook-token-12")},
		"other case":        {want, []byte("HOOK-TOKEN-1")},
		"never set":         {nil, nil},
		"never set, sent":   {nil, []byte("hook-token-1")},
		"empty, both empty": {[]byte{}, []byte{}},
	} {
		if TokenEqual(c.want, c.got) {
			t.Errorf("%s: matched", name)
		}
	}
}
