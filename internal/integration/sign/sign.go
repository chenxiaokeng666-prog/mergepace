// Package sign makes and checks the HMAC-SHA256 signatures integrations
// put on what they send and check on what arrives: "sha256=" and the hex
// HMAC of the exact bytes, compared in constant time. A signature can
// also cover a timestamp, so a receiver can refuse an old message sent
// again (a replay). TokenEqual checks a shared token a service sends as
// it is (a per-hook secret in a header), also in constant time.
package sign

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"
)

// Prefix starts every signature.
const Prefix = "sha256="

// Errors VerifyAt returns. Neither says more than which check failed.
var (
	ErrBadSignature  = errors.New("the signature doesn't match: check that both sides use the same secret and sign the exact body")
	ErrOutsideWindow = errors.New("the signed time is too far from now: check the sender's clock, or the message was sent again later")
)

// Sign returns the signature of payload under secret: Prefix and the hex
// HMAC-SHA256.
func Sign(secret, payload []byte) string {
	return Prefix + hex.EncodeToString(mac(secret, nil, payload))
}

// Verify reports whether sig is the signature of payload under secret
// (upper- or lower-case hex). An empty secret never verifies.
func Verify(secret, payload []byte, sig string) bool {
	return verify(secret, nil, payload, sig)
}

// SignAt signs payload together with the time at: the signed bytes are
// the Unix time in seconds, ".", then payload. It returns the signature
// and the time as sent (decimal seconds), for two headers.
func SignAt(secret, payload []byte, at time.Time) (sig, timestamp string) {
	timestamp = strconv.FormatInt(at.Unix(), 10)
	return Prefix + hex.EncodeToString(mac(secret, []byte(timestamp+"."), payload)), timestamp
}

// VerifyAt checks a SignAt signature: sig must sign timestamp and payload
// under secret, and timestamp must be within window of now, before or
// after. It returns ErrBadSignature or ErrOutsideWindow. A window of 0 or
// less refuses everything. Within the window the same message verifies
// again: a receiver that must act only once remembers what it has seen
// for the window's length.
func VerifyAt(secret, payload []byte, sig, timestamp string, now time.Time, window time.Duration) error {
	secs, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil || timestamp != strconv.FormatInt(secs, 10) {
		return ErrBadSignature
	}
	if !verify(secret, []byte(timestamp+"."), payload, sig) {
		return ErrBadSignature
	}
	if window <= 0 {
		return ErrOutsideWindow
	}
	d := now.Sub(time.Unix(secs, 0))
	if d > window || d < -window {
		return ErrOutsideWindow
	}
	return nil
}

// TokenEqual reports whether got is the shared token want, for a service
// that sends its secret as it is rather than a signature. The compare
// takes the same time whatever the tokens hold and however long they are
// (it compares their SHA-256 digests), so neither a wrong byte nor a
// wrong length shows in the timing. An empty want never matches, so a
// token that was never set refuses everything.
func TokenEqual(want, got []byte) bool {
	if len(want) == 0 {
		return false
	}
	w, g := sha256.Sum256(want), sha256.Sum256(got)
	return subtle.ConstantTimeCompare(w[:], g[:]) == 1
}

func verify(secret, prefix, payload []byte, sig string) bool {
	if len(secret) == 0 {
		return false
	}
	h, ok := strings.CutPrefix(sig, Prefix)
	if !ok {
		return false
	}
	got, err := hex.DecodeString(h)
	if err != nil {
		return false
	}
	return hmac.Equal(got, mac(secret, prefix, payload))
}

func mac(secret, prefix, payload []byte) []byte {
	m := hmac.New(sha256.New, secret)
	m.Write(prefix)
	m.Write(payload)
	return m.Sum(nil)
}
