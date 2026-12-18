// Package idtoken checks a signed ID token (a JWS in compact form) from an
// identity provider against the provider's published keys, for the
// identity adapters on the integrations base (docs/design/access,
// "Identity providers"). It reads the keys (the JWKS) through
// integration.Client, keeps them with a cap, and reads them again once when
// a token names a key it doesn't know, never more than once a minute per
// provider.
//
// Only RS256 and ES256 are accepted, through the standard library;
// "none", the HMAC algorithms and every other one are refused. The issuer,
// the audience (and azp when there are several, or when it is given), the
// times (exp, nbf, iat, with at most two minutes of clock skew) and the
// nonce are checked. An error says what failed, never the token, a key
// or a claim's value; nothing here logs.
package idtoken

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math"
	"math/big"
	"strings"
	"sync"
	"time"

	"github.com/mergepace/mergepace/internal/integration"
)

// The limits.
const (
	// MaxSkew is the most a token's times may be off from the clock.
	MaxSkew = 2 * time.Minute
	// MinReread is the shortest time between two reads of one provider's
	// keys: a token naming an unknown key reads them again at most this
	// often.
	MinReread = time.Minute
	// DefaultMaxAge is how long read keys are trusted before the next
	// token reads them again.
	DefaultMaxAge = 24 * time.Hour
	// DefaultMaxKeys is the most keys kept for one provider.
	DefaultMaxKeys = 20
	// MaxTokenLen is the longest token read, in bytes.
	MaxTokenLen = 32 << 10
	// minRSABits is the smallest RSA key accepted.
	minRSABits = 2048
)

// Reason is what was wrong with a token, for callers and tests; the
// error's message says it in plain words.
type Reason string

// The reasons.
const (
	ReasonMalformed   Reason = "malformed"     // not a JWS in compact form, or claims that can't be read
	ReasonAlgorithm   Reason = "algorithm"     // an algorithm other than RS256 or ES256
	ReasonUnknownKey  Reason = "unknown_key"   // no published key has the token's key ID
	ReasonKeys        Reason = "keys"          // the provider's keys couldn't be read
	ReasonSignature   Reason = "signature"     // the signature doesn't match
	ReasonIssuer      Reason = "issuer"        // not from the expected issuer
	ReasonAudience    Reason = "audience"      // not for this client (aud or azp)
	ReasonNonce       Reason = "nonce"         // not the sign-in Mergepace started
	ReasonExpired     Reason = "expired"       // past exp
	ReasonNotYetValid Reason = "not_yet_valid" // before nbf, or iat in the future
	ReasonClaims      Reason = "claims"        // a required claim is missing
	ReasonSetup       Reason = "setup"         // the Verifier itself is missing something
)

// Error is a token that didn't pass. Its message is plain words and never
// holds the token, a key or a claim's value.
type Error struct {
	Reason Reason
	msg    string
	err    error
}

func (e *Error) Error() string { return e.msg }

// Unwrap returns the cause, when there is one (the keys' read error, which
// is an integration error in plain words).
func (e *Error) Unwrap() error { return e.err }

func fail(r Reason, msg string) *Error { return &Error{Reason: r, msg: msg} }

// ReasonOf is err's Reason, or "" when err isn't an *Error.
func ReasonOf(err error) Reason {
	var e *Error
	if errors.As(err, &e) {
		return e.Reason
	}
	return ""
}

const signInAgain = " Sign in again; if it keeps happening, check this sign-in's settings."

// Claims are a verified token's claims.
type Claims struct {
	Issuer  string // iss
	Subject string // sub: the person's stable ID at the issuer
	// Values are all the token's claims, as JSON decodes them (numbers as
	// json.Number).
	Values map[string]any
}

// Verifier checks one provider's tokens for one client. Set the fields
// before the first call; it is safe for concurrent use.
type Verifier struct {
	// Issuer is the provider's issuer, compared exactly with iss.
	Issuer string
	// Audience is this client's ID at the provider: aud must hold it, and
	// azp, when given (or needed because aud holds several), must be it.
	Audience string
	// Keys are the provider's published keys.
	Keys *Keys
	// Now is the clock; time.Now when nil.
	Now func() time.Time
}

// Keys are one provider's published keys (its JWKS), read when needed and
// kept with a cap. Use one Keys per provider; it is safe for concurrent
// use.
type Keys struct {
	// Client reads the keys; its Name and Title say which provider.
	Client *integration.Client
	// URL is the provider's jwks_uri.
	URL string
	// MaxAge is how long read keys are trusted; DefaultMaxAge when 0.
	MaxAge time.Duration
	// MaxKeys is the most keys kept; DefaultMaxKeys when 0. Keys past it
	// in the provider's list are dropped.
	MaxKeys int

	// read is held while the keys are read, so callers waiting on the
	// same read don't start another.
	read sync.Mutex
	mu   sync.Mutex
	set  map[string]publicKey
	// readAt is when set was read; zero before the first good read.
	readAt time.Time
	// tried is when the latest read started, good or not.
	tried time.Time
}

// publicKey is one published key, with the one algorithm it verifies.
type publicKey struct {
	alg string // RS256 or ES256
	rsa *rsa.PublicKey
	ec  *ecdsa.PublicKey
}

// Verify checks token and returns its claims. nonce is the one Mergepace
// sent when it started this sign-in; an empty nonce is refused.
func (v *Verifier) Verify(ctx context.Context, token, nonce string) (*Claims, error) {
	if v.Issuer == "" || v.Audience == "" || v.Keys == nil || v.Keys.Client == nil || v.Keys.URL == "" {
		return nil, fail(ReasonSetup, "This sign-in isn't set up completely (its issuer, client ID or keys address is missing). Finish its settings, then sign in again.")
	}
	if nonce == "" {
		return nil, fail(ReasonSetup, "This sign-in wasn't started by Mergepace (it has no nonce). Start the sign-in again from Mergepace.")
	}
	now := time.Now()
	if v.Now != nil {
		now = v.Now()
	}

	head, payload, signed, sig, err := split(token)
	if err != nil {
		return nil, err
	}
	var h struct {
		Alg  string          `json:"alg"`
		Kid  string          `json:"kid"`
		Crit json.RawMessage `json:"crit"`
	}
	if err := decodeObject(head, &h); err != nil {
		return nil, fail(ReasonMalformed, "The sign-in token's header can't be read."+signInAgain)
	}
	if h.Alg != "RS256" && h.Alg != "ES256" {
		return nil, fail(ReasonAlgorithm, "The sign-in token isn't signed with RS256 or ES256, the only ways Mergepace accepts. Set the provider to sign ID tokens with RS256 or ES256, then sign in again.")
	}
	if h.Crit != nil {
		return nil, fail(ReasonMalformed, "The sign-in token asks for header extensions Mergepace doesn't support."+signInAgain)
	}
	if h.Kid == "" {
		return nil, fail(ReasonUnknownKey, "The sign-in token doesn't name the key it was signed with."+signInAgain)
	}
	key, err := v.Keys.lookup(ctx, h.Kid, now)
	if err != nil {
		return nil, err
	}
	if key.alg != h.Alg {
		return nil, fail(ReasonAlgorithm, "The sign-in token's algorithm doesn't match its key's."+signInAgain)
	}
	if !key.verify(signed, sig) {
		return nil, fail(ReasonSignature, "The sign-in token's signature doesn't match the provider's key."+signInAgain)
	}

	values := map[string]any{}
	if err := decodeObject(payload, &values); err != nil {
		return nil, fail(ReasonMalformed, "The sign-in token's claims can't be read."+signInAgain)
	}
	return v.check(values, nonce, now)
}

// check checks verified claims.
func (v *Verifier) check(values map[string]any, nonce string, now time.Time) (*Claims, error) {
	iss, _ := values["iss"].(string)
	if subtle.ConstantTimeCompare([]byte(iss), []byte(v.Issuer)) != 1 {
		return nil, fail(ReasonIssuer, "The sign-in token isn't from this sign-in's provider (its issuer doesn't match). Check the issuer address in this sign-in's settings, then sign in again.")
	}
	aud, ok := audiences(values["aud"])
	if !ok || !contains(aud, v.Audience) {
		return nil, fail(ReasonAudience, "The sign-in token isn't for Mergepace (its audience doesn't match the client ID). Check the client ID in this sign-in's settings, then sign in again.")
	}
	azp, has := values["azp"]
	if has || len(aud) > 1 {
		if s, _ := azp.(string); s != v.Audience {
			return nil, fail(ReasonAudience, "The sign-in token was given to another app (its authorized party isn't Mergepace's client ID)."+signInAgain)
		}
	}
	got, _ := values["nonce"].(string)
	if subtle.ConstantTimeCompare([]byte(got), []byte(nonce)) != 1 {
		return nil, fail(ReasonNonce, "The sign-in token doesn't belong to the sign-in Mergepace started. Start the sign-in again from Mergepace.")
	}

	exp, ok := seconds(values["exp"])
	if !ok {
		return nil, fail(ReasonClaims, "The sign-in token has no valid expiry time."+signInAgain)
	}
	iat, ok := seconds(values["iat"])
	if !ok {
		return nil, fail(ReasonClaims, "The sign-in token has no valid issue time."+signInAgain)
	}
	if !now.Before(exp.Add(MaxSkew)) {
		return nil, fail(ReasonExpired, "The sign-in token has expired."+signInAgain+" Also check that this server's clock is right.")
	}
	if iat.After(now.Add(MaxSkew)) {
		return nil, fail(ReasonNotYetValid, "The sign-in token was issued in the future. Check that this server's clock is right, then sign in again.")
	}
	if raw, has := values["nbf"]; has {
		nbf, ok := seconds(raw)
		if !ok {
			return nil, fail(ReasonClaims, "The sign-in token's not-before time can't be read."+signInAgain)
		}
		if nbf.After(now.Add(MaxSkew)) {
			return nil, fail(ReasonNotYetValid, "The sign-in token isn't valid yet. Check that this server's clock is right, then sign in again.")
		}
	}
	sub, _ := values["sub"].(string)
	if sub == "" {
		return nil, fail(ReasonClaims, "The sign-in token doesn't say who signed in (it has no subject)."+signInAgain)
	}
	return &Claims{Issuer: iss, Subject: sub, Values: values}, nil
}

// split splits a compact JWS into its decoded header, payload and
// signature, and the signed part (header.payload as sent).
func split(token string) (head, payload, signed, sig []byte, err error) {
	bad := fail(ReasonMalformed, "The sign-in token isn't a signed token Mergepace can read."+signInAgain)
	if len(token) == 0 || len(token) > MaxTokenLen {
		return nil, nil, nil, nil, bad
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return nil, nil, nil, nil, bad
	}
	var out [3][]byte
	for i, p := range parts {
		b, err := base64.RawURLEncoding.Strict().DecodeString(p)
		if err != nil {
			return nil, nil, nil, nil, bad
		}
		out[i] = b
	}
	return out[0], out[1], []byte(parts[0] + "." + parts[1]), out[2], nil
}

// decodeObject decodes a JSON object into out, refusing one that names a
// member twice (so two readers can't see different claims) or has
// anything after it.
func decodeObject(b []byte, out any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	t, err := d.Token()
	if err != nil || t != json.Delim('{') {
		return errors.New("not an object")
	}
	seen := map[string]bool{}
	for d.More() {
		t, err := d.Token()
		if err != nil {
			return err
		}
		name, _ := t.(string)
		if seen[name] {
			return errors.New("a member is named twice")
		}
		seen[name] = true
		var skip json.RawMessage
		if err := d.Decode(&skip); err != nil {
			return err
		}
	}
	if _, err := d.Token(); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("something after the object")
	}
	d = json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	return d.Decode(out)
}

// audiences reads aud: one string or a non-empty list of strings.
func audiences(v any) ([]string, bool) {
	switch a := v.(type) {
	case string:
		return []string{a}, a != ""
	case []any:
		out := make([]string, 0, len(a))
		for _, x := range a {
			s, ok := x.(string)
			if !ok {
				return nil, false
			}
			out = append(out, s)
		}
		return out, len(out) > 0
	}
	return nil, false
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if subtle.ConstantTimeCompare([]byte(s), []byte(want)) == 1 {
			return true
		}
	}
	return false
}

// seconds reads a NumericDate (seconds since 1970, possibly with a
// fraction).
func seconds(v any) (time.Time, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return time.Time{}, false
	}
	f, err := n.Float64()
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 || f > 1<<40 {
		return time.Time{}, false
	}
	sec, frac := math.Modf(f)
	return time.Unix(int64(sec), int64(frac*1e9)), true
}

// verify checks sig over signed.
func (k publicKey) verify(signed, sig []byte) bool {
	sum := sha256.Sum256(signed)
	switch k.alg {
	case "RS256":
		return k.rsa != nil && rsa.VerifyPKCS1v15(k.rsa, crypto.SHA256, sum[:], sig) == nil
	case "ES256":
		if k.ec == nil || len(sig) != 64 {
			return false
		}
		r, s := new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])
		return ecdsa.Verify(k.ec, sum[:], r, s)
	}
	return false
}

// lookup returns the key named kid, reading the keys when there are none
// yet, when they are older than MaxAge, or when kid isn't among them, but
// never more than once per MinReread.
func (k *Keys) lookup(ctx context.Context, kid string, now time.Time) (publicKey, error) {
	if key, ok, _ := k.cached(kid, now); ok {
		return key, nil
	}
	k.read.Lock()
	defer k.read.Unlock()
	// A read that finished while this one waited may have the key.
	key, ok, fresh := k.cached(kid, now)
	if ok {
		return key, nil
	}
	k.mu.Lock()
	throttled := !k.tried.IsZero() && now.Sub(k.tried) < MinReread
	if !throttled {
		k.tried = now
	}
	k.mu.Unlock()
	if throttled {
		if fresh {
			return publicKey{}, fail(ReasonUnknownKey, "The sign-in token was signed with a key the provider doesn't publish."+signInAgain)
		}
		return publicKey{}, fail(ReasonKeys, "Mergepace couldn't read the provider's keys a moment ago. Try signing in again in a minute.")
	}
	set, err := k.fetch(ctx)
	if err != nil {
		return publicKey{}, &Error{Reason: ReasonKeys, err: err,
			msg: "Mergepace couldn't read the provider's keys: " + err.Error()}
	}
	k.mu.Lock()
	k.set, k.readAt = set, now
	k.mu.Unlock()
	if key, ok := set[kid]; ok {
		return key, nil
	}
	return publicKey{}, fail(ReasonUnknownKey, "The sign-in token was signed with a key the provider doesn't publish."+signInAgain)
}

// cached returns the key named kid from keys still fresh at now; fresh
// says whether the kept keys are fresh at all.
func (k *Keys) cached(kid string, now time.Time) (key publicKey, ok, fresh bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	maxAge := k.MaxAge
	if maxAge <= 0 {
		maxAge = DefaultMaxAge
	}
	if k.readAt.IsZero() || now.Sub(k.readAt) >= maxAge {
		return publicKey{}, false, false
	}
	key, ok = k.set[kid]
	return key, ok, true
}

// jwk is one key of a JWKS, as far as it is read.
type jwk struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	N   string `json:"n"`
	E   string `json:"e"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

// fetch reads the JWKS and keeps the usable keys, at most MaxKeys. A key
// with no ID, one not for signing, one of another type or algorithm, or
// one that doesn't parse is skipped; a key ID given twice is dropped
// altogether, as it is ambiguous.
func (k *Keys) fetch(ctx context.Context) (map[string]publicKey, error) {
	var doc struct {
		Keys []json.RawMessage `json:"keys"`
	}
	if _, err := k.Client.JSON(ctx, integration.Request{URL: k.URL, Idempotent: true}, nil, &doc); err != nil {
		return nil, err
	}
	max := k.MaxKeys
	if max <= 0 {
		max = DefaultMaxKeys
	}
	set := map[string]publicKey{}
	twice := map[string]bool{}
	for _, raw := range doc.Keys {
		var j jwk
		if json.Unmarshal(raw, &j) != nil || j.Kid == "" || (j.Use != "" && j.Use != "sig") {
			continue
		}
		key, ok := parseJWK(j)
		if !ok {
			continue
		}
		if _, dup := set[j.Kid]; dup || twice[j.Kid] {
			delete(set, j.Kid)
			twice[j.Kid] = true
			continue
		}
		if len(set) >= max {
			continue
		}
		set[j.Kid] = key
	}
	return set, nil
}

// parseJWK reads an RSA key (for RS256) or a P-256 key (for ES256).
func parseJWK(j jwk) (publicKey, bool) {
	dec := base64.RawURLEncoding.Strict()
	switch j.Kty {
	case "RSA":
		if j.Alg != "" && j.Alg != "RS256" {
			return publicKey{}, false
		}
		n, err1 := dec.DecodeString(j.N)
		e, err2 := dec.DecodeString(j.E)
		if err1 != nil || err2 != nil || len(e) == 0 || len(e) > 4 || len(n) > 2048 {
			return publicKey{}, false
		}
		pub := &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
		if pub.N.BitLen() < minRSABits || pub.E < 3 || pub.E%2 == 0 {
			return publicKey{}, false
		}
		return publicKey{alg: "RS256", rsa: pub}, true
	case "EC":
		if j.Crv != "P-256" || (j.Alg != "" && j.Alg != "ES256") {
			return publicKey{}, false
		}
		x, err1 := dec.DecodeString(j.X)
		y, err2 := dec.DecodeString(j.Y)
		if err1 != nil || err2 != nil || len(x) != 32 || len(y) != 32 {
			return publicKey{}, false
		}
		pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), append(append([]byte{4}, x...), y...))
		if err != nil {
			return publicKey{}, false
		}
		return publicKey{alg: "ES256", ec: pub}, true
	}
	return publicKey{}, false
}
