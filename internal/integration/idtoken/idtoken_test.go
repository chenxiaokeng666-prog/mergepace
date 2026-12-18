package idtoken

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/integration"
	"github.com/mergepace/mergepace/internal/integration/integrationtest"
)

const (
	issuer   = "https://login.example.com/tenant-1/v2.0"
	clientID = "client-123"
	nonce    = "nonce-6f1c2a9e"
)

// The test keys, made once: a 2048-bit RSA key takes a while under -race.
var (
	keysOnce        sync.Once
	rsaKey, rsaKey2 *rsa.PrivateKey
	ecKey           *ecdsa.PrivateKey
)

func testKeys(t *testing.T) {
	t.Helper()
	keysOnce.Do(func() {
		var err error
		if rsaKey, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
			panic(err)
		}
		if rsaKey2, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
			panic(err)
		}
		if ecKey, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader); err != nil {
			panic(err)
		}
	})
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func rsaJWK(kid string, k *rsa.PrivateKey) map[string]any {
	return map[string]any{"kty": "RSA", "kid": kid, "use": "sig", "alg": "RS256",
		"n": b64(k.N.Bytes()), "e": b64(big.NewInt(int64(k.E)).Bytes())}
}

func ecJWK(kid string, k *ecdsa.PrivateKey) map[string]any {
	pub, err := k.PublicKey.Bytes()
	if err != nil {
		panic(err)
	}
	return map[string]any{"kty": "EC", "kid": kid, "crv": "P-256", "x": b64(pub[1:33]), "y": b64(pub[33:])}
}

func encode(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b64(b)
}

// sign makes a compact JWS of header and claims, signed for header's alg.
func sign(header, claims any) string {
	return signRaw(encode(header), encode(claims), header.(map[string]any)["alg"])
}

func signRaw(head, payload string, alg any) string {
	signed := head + "." + payload
	sum := sha256.Sum256([]byte(signed))
	var sig []byte
	switch alg {
	case "RS256":
		var err error
		if sig, err = rsa.SignPKCS1v15(rand.Reader, rsaKey, crypto.SHA256, sum[:]); err != nil {
			panic(err)
		}
	case "ES256":
		r, s, err := ecdsa.Sign(rand.Reader, ecKey, sum[:])
		if err != nil {
			panic(err)
		}
		sig = append(r.FillBytes(make([]byte, 32)), s.FillBytes(make([]byte, 32))...)
	case "HS256":
		// The classic confusion: the RSA public key used as an HMAC secret.
		m := hmac.New(sha256.New, rsaKey.N.Bytes())
		m.Write([]byte(signed))
		sig = m.Sum(nil)
	default:
		sig = []byte("x")
	}
	return signed + "." + b64(sig)
}

// provider is a fake identity provider: its JWKS, how often it was read,
// and a Verifier for it on a fake clock.
type provider struct {
	v     *Verifier
	keys  *Keys
	now   time.Time
	mu    sync.Mutex
	jwks  []map[string]any
	fail  bool
	reads atomic.Int32
	logs  *bytes.Buffer
}

var spec = integration.Spec{Name: "idtoken_test", Title: "The sign-in provider", Area: integration.AreaIdentity, Docs: "docs/integrations.md"}

func newProvider(t *testing.T, jwks ...map[string]any) *provider {
	t.Helper()
	testKeys(t)
	f := integrationtest.Start(t, spec)
	p := &provider{now: time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC), jwks: jwks, logs: &bytes.Buffer{}}
	f.Client.Log = slog.New(slog.NewTextHandler(p.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	f.Client.Retries = -1
	f.Serve(func(w http.ResponseWriter, r *http.Request) {
		p.reads.Add(1)
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.fail {
			w.WriteHeader(http.StatusInternalServerError)
			w.Write([]byte(`{"error":"` + f.Secret + `"}`))
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"keys": p.jwks})
	})
	p.keys = &Keys{Client: f.Client, URL: f.URL + "/keys"}
	p.v = &Verifier{Issuer: issuer, Audience: clientID, Keys: p.keys, Now: func() time.Time {
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.now
	}}
	return p
}

func (p *provider) advance(d time.Duration) {
	p.mu.Lock()
	p.now = p.now.Add(d)
	p.mu.Unlock()
}

func (p *provider) publish(jwks ...map[string]any) {
	p.mu.Lock()
	p.jwks = jwks
	p.mu.Unlock()
}

func (p *provider) claims() map[string]any {
	return map[string]any{"iss": issuer, "aud": clientID, "sub": "person-42", "nonce": nonce,
		"iat": p.now.Unix(), "exp": p.now.Add(time.Hour).Unix(), "email": "a@example.com"}
}

func rs(kid string) map[string]any { return map[string]any{"alg": "RS256", "kid": kid, "typ": "JWT"} }

// A token signed by a test key passes, RS256 and ES256 alike, and its
// claims come back.
func TestVerifyPasses(t *testing.T) {
	t.Parallel()
	p := newProvider(t, rsaJWKOnce(t, "r1"), ecJWKOnce(t, "e1"))
	for _, alg := range []string{"RS256", "ES256"} {
		kid := map[string]string{"RS256": "r1", "ES256": "e1"}[alg]
		c, err := p.v.Verify(context.Background(), sign(map[string]any{"alg": alg, "kid": kid}, p.claims()), nonce)
		if err != nil {
			t.Fatalf("%s: %v", alg, err)
		}
		if c.Issuer != issuer || c.Subject != "person-42" || c.Values["email"] != "a@example.com" {
			t.Errorf("%s: claims %+v", alg, c)
		}
	}
	if n := p.reads.Load(); n != 1 {
		t.Errorf("the keys were read %d times, want once", n)
	}
}

func rsaJWKOnce(t *testing.T, kid string) map[string]any { testKeys(t); return rsaJWK(kid, rsaKey) }
func ecJWKOnce(t *testing.T, kid string) map[string]any  { testKeys(t); return ecJWK(kid, ecKey) }

// Each bad token is refused, with its reason, and no error holds the
// token, its parts, the nonce, a claim's value or key material.
func TestVerifyRefuses(t *testing.T) {
	t.Parallel()
	p := newProvider(t, rsaJWKOnce(t, "r1"), ecJWKOnce(t, "e1"), rsaJWK("other", rsaKey2))
	with := func(change func(c map[string]any)) string {
		c := p.claims()
		change(c)
		return sign(rs("r1"), c)
	}
	good := sign(rs("r1"), p.claims())
	parts := strings.Split(good, ".")
	tampered := p.claims()
	tampered["sub"] = "someone-else"
	cases := []struct {
		name  string
		token string
		nonce string
		want  Reason
	}{
		{"wrong issuer", with(func(c map[string]any) { c["iss"] = "https://evil.example.com" }), nonce, ReasonIssuer},
		{"issuer missing", with(func(c map[string]any) { delete(c, "iss") }), nonce, ReasonIssuer},
		{"wrong audience", with(func(c map[string]any) { c["aud"] = "client-999" }), nonce, ReasonAudience},
		{"audience list without azp", with(func(c map[string]any) { c["aud"] = []string{clientID, "other"} }), nonce, ReasonAudience},
		{"wrong azp", with(func(c map[string]any) { c["aud"] = []string{clientID, "other"}; c["azp"] = "other" }), nonce, ReasonAudience},
		{"azp given for another app", with(func(c map[string]any) { c["azp"] = "other" }), nonce, ReasonAudience},
		{"wrong nonce", good, "nonce-other", ReasonNonce},
		{"no nonce in the token", with(func(c map[string]any) { delete(c, "nonce") }), nonce, ReasonNonce},
		{"no nonce asked for", good, "", ReasonSetup},
		{"expired past the skew", with(func(c map[string]any) { c["exp"] = p.now.Add(-MaxSkew - time.Second).Unix() }), nonce, ReasonExpired},
		{"not yet valid", with(func(c map[string]any) { c["nbf"] = p.now.Add(MaxSkew + time.Minute).Unix() }), nonce, ReasonNotYetValid},
		{"issued in the future", with(func(c map[string]any) { c["iat"] = p.now.Add(MaxSkew + time.Minute).Unix() }), nonce, ReasonNotYetValid},
		{"no expiry", with(func(c map[string]any) { delete(c, "exp") }), nonce, ReasonClaims},
		{"expiry as text", with(func(c map[string]any) { c["exp"] = "tomorrow" }), nonce, ReasonClaims},
		{"no issue time", with(func(c map[string]any) { delete(c, "iat") }), nonce, ReasonClaims},
		{"no subject", with(func(c map[string]any) { delete(c, "sub") }), nonce, ReasonClaims},
		{"alg none", signRaw(encode(map[string]any{"alg": "none", "kid": "r1"}), parts[1], "none"), nonce, ReasonAlgorithm},
		{"alg none, no signature", encode(map[string]any{"alg": "none"}) + "." + parts[1] + ".", nonce, ReasonMalformed},
		{"HS256 with the public key", sign(map[string]any{"alg": "HS256", "kid": "r1"}, p.claims()), nonce, ReasonAlgorithm},
		{"ES256 header on an RSA key", sign(map[string]any{"alg": "ES256", "kid": "r1"}, p.claims()), nonce, ReasonAlgorithm},
		{"unknown key", sign(rs("r9"), p.claims()), nonce, ReasonUnknownKey},
		{"no key ID", sign(map[string]any{"alg": "RS256"}, p.claims()), nonce, ReasonUnknownKey},
		{"signed by another key", sign(rs("other"), p.claims()), nonce, ReasonSignature},
		{"tampered payload", parts[0] + "." + encode(tampered) + "." + parts[2], nonce, ReasonSignature},
		{"tampered signature", parts[0] + "." + parts[1] + "." + b64(bytes.Repeat([]byte{1}, 256)), nonce, ReasonSignature},
		{"crit header", sign(map[string]any{"alg": "RS256", "kid": "r1", "crit": []string{"exp"}}, p.claims()), nonce, ReasonMalformed},
		{"a claim named twice", signRaw(parts[0], b64([]byte(`{"iss":"`+issuer+`","iss":"https://evil.example.com"}`)), "RS256"), nonce, ReasonMalformed},
		{"two parts", parts[0] + "." + parts[1], nonce, ReasonMalformed},
		{"padded base64", parts[0] + "=." + parts[1] + "." + parts[2], nonce, ReasonMalformed},
		{"too long", strings.Repeat("a", MaxTokenLen+1), nonce, ReasonMalformed},
		{"empty", "", nonce, ReasonMalformed},
	}
	secrets := []string{good, parts[1], parts[2], nonce, "person-42", "a@example.com", b64(rsaKey.N.Bytes())[:40]}
	for _, c := range cases {
		_, err := p.v.Verify(context.Background(), c.token, c.nonce)
		if got := ReasonOf(err); got != c.want {
			t.Errorf("%s: reason %q (%v), want %q", c.name, got, err, c.want)
			continue
		}
		for _, s := range append(secrets, c.token) {
			if len(s) > 8 && strings.Contains(err.Error(), s) {
				t.Errorf("%s: the error holds %q: %v", c.name, s, err)
			}
		}
	}
	if p.logs.Len() != 0 {
		t.Errorf("logged: %s", p.logs)
	}
}

// Times within the two minutes of skew still pass.
func TestVerifySkew(t *testing.T) {
	t.Parallel()
	p := newProvider(t, rsaJWKOnce(t, "r1"))
	c := p.claims()
	c["exp"] = p.now.Add(-MaxSkew + time.Second).Unix()
	c["nbf"] = p.now.Add(MaxSkew - time.Second).Unix()
	c["iat"] = p.now.Add(MaxSkew - time.Second).Unix()
	if _, err := p.v.Verify(context.Background(), sign(rs("r1"), c), nonce); err != nil {
		t.Fatal(err)
	}
	// A list of audiences with azp set to this client passes.
	c = p.claims()
	c["aud"], c["azp"] = []string{"other", clientID}, clientID
	if _, err := p.v.Verify(context.Background(), sign(rs("r1"), c), nonce); err != nil {
		t.Fatal(err)
	}
}

// A JWKS with no key for the token refuses it; an empty one too.
func TestVerifyNoMatchingKey(t *testing.T) {
	t.Parallel()
	for name, jwks := range map[string][]map[string]any{
		"empty":       nil,
		"other keys":  {rsaJWKOnce(t, "x1"), ecJWKOnce(t, "x2")},
		"not signing": {func() map[string]any { k := rsaJWKOnce(t, "r1"); k["use"] = "enc"; return k }()},
		"weak alg":    {func() map[string]any { k := rsaJWKOnce(t, "r1"); k["alg"] = "RS512"; return k }()},
		"kid twice":   {rsaJWKOnce(t, "r1"), rsaJWK("r1", rsaKey2)},
	} {
		p := newProvider(t, jwks...)
		_, err := p.v.Verify(context.Background(), sign(rs("r1"), p.claims()), nonce)
		if ReasonOf(err) != ReasonUnknownKey {
			t.Errorf("%s: %v, want an unknown key", name, err)
		}
	}
}

// A token naming an unknown key reads the keys again, but at most once a
// minute; a key published since is then found.
func TestUnknownKeyRereadsOncePerMinute(t *testing.T) {
	t.Parallel()
	p := newProvider(t, rsaJWKOnce(t, "r1"))
	ctx := context.Background()
	if _, err := p.v.Verify(ctx, sign(rs("r1"), p.claims()), nonce); err != nil {
		t.Fatal(err)
	}
	p.publish(rsaJWKOnce(t, "r1"), ecJWKOnce(t, "e1"))
	es := map[string]any{"alg": "ES256", "kid": "e1"}
	p.advance(10 * time.Second)
	for i := 0; i < 5; i++ {
		_, err := p.v.Verify(ctx, sign(es, p.claims()), nonce)
		if ReasonOf(err) != ReasonUnknownKey {
			t.Fatalf("try %d: %v, want an unknown key (no reread within a minute)", i, err)
		}
		p.advance(5 * time.Second)
	}
	if n := p.reads.Load(); n != 1 {
		t.Fatalf("read %d times within the minute, want 1", n)
	}
	// The known key still works meanwhile, without a read.
	if _, err := p.v.Verify(ctx, sign(rs("r1"), p.claims()), nonce); err != nil {
		t.Fatal(err)
	}
	p.advance(30 * time.Second)
	if _, err := p.v.Verify(ctx, sign(es, p.claims()), nonce); err != nil {
		t.Fatalf("after a minute: %v", err)
	}
	if n := p.reads.Load(); n != 2 {
		t.Fatalf("read %d times, want 2", n)
	}
	// Each new unknown key costs at most one read a minute.
	for i := 0; i < 3; i++ {
		p.v.Verify(ctx, sign(rs(fmt.Sprintf("bogus-%d", i)), p.claims()), nonce)
	}
	if n := p.reads.Load(); n != 2 {
		t.Fatalf("bogus key IDs read %d times, want no more reads", n-2)
	}
}

// Many sign-ins at once on a cold cache read the keys once.
func TestConcurrentColdRead(t *testing.T) {
	t.Parallel()
	p := newProvider(t, rsaJWKOnce(t, "r1"))
	tok := sign(rs("r1"), p.claims())
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := p.v.Verify(context.Background(), tok, nonce)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	if n := p.reads.Load(); n != 1 {
		t.Errorf("read %d times, want 1", n)
	}
}

// Keys older than MaxAge aren't trusted: the next token reads them again,
// and when that read fails the token is refused (fail closed), with an
// error that holds nothing secret.
func TestStaleKeysFailClosed(t *testing.T) {
	t.Parallel()
	p := newProvider(t, rsaJWKOnce(t, "r1"))
	ctx := context.Background()
	if _, err := p.v.Verify(ctx, sign(rs("r1"), p.claims()), nonce); err != nil {
		t.Fatal(err)
	}
	p.advance(DefaultMaxAge)
	p.mu.Lock()
	p.fail = true
	p.mu.Unlock()
	tok := sign(rs("r1"), p.claims())
	_, err := p.v.Verify(ctx, tok, nonce)
	if ReasonOf(err) != ReasonKeys {
		t.Fatalf("%v, want the keys couldn't be read", err)
	}
	if strings.Contains(err.Error(), "kitsecret") || strings.Contains(err.Error(), "/keys") || strings.Contains(err.Error(), tok) {
		t.Errorf("the error holds a secret, the address's path or the token: %v", err)
	}
	// Within the minute, no new read.
	p.advance(30 * time.Second)
	if _, err := p.v.Verify(ctx, tok, nonce); ReasonOf(err) != ReasonKeys {
		t.Fatalf("%v, want the keys couldn't be read", err)
	}
	if n := p.reads.Load(); n != 2 {
		t.Fatalf("read %d times, want 2", n)
	}
	p.mu.Lock()
	p.fail = false
	p.mu.Unlock()
	p.advance(30 * time.Second)
	if _, err := p.v.Verify(ctx, tok, nonce); err != nil {
		t.Fatalf("once the keys read again: %v", err)
	}
	if strings.Contains(p.logs.String(), "kitsecret") || strings.Contains(p.logs.String(), tok) {
		t.Errorf("logged a secret: %s", p.logs)
	}
}

// The key cache has a cap: keys past MaxKeys are dropped.
func TestKeyCacheCap(t *testing.T) {
	t.Parallel()
	testKeys(t)
	var jwks []map[string]any
	for i := 0; i < DefaultMaxKeys+10; i++ {
		jwks = append(jwks, rsaJWK(fmt.Sprintf("k%02d", i), rsaKey))
	}
	p := newProvider(t, jwks...)
	if _, err := p.v.Verify(context.Background(), sign(rs("k00"), p.claims()), nonce); err != nil {
		t.Fatal(err)
	}
	p.keys.mu.Lock()
	n := len(p.keys.set)
	p.keys.mu.Unlock()
	if n != DefaultMaxKeys {
		t.Errorf("kept %d keys, want %d", n, DefaultMaxKeys)
	}
	if _, err := p.v.Verify(context.Background(), sign(rs(fmt.Sprintf("k%02d", DefaultMaxKeys+5)), p.claims()), nonce); ReasonOf(err) != ReasonUnknownKey {
		t.Errorf("a key past the cap: %v, want an unknown key", err)
	}
}

// A Verifier missing its issuer, client ID or keys refuses every token.
func TestVerifierSetup(t *testing.T) {
	t.Parallel()
	p := newProvider(t, rsaJWKOnce(t, "r1"))
	tok := sign(rs("r1"), p.claims())
	for name, v := range map[string]*Verifier{
		"no issuer":   {Audience: clientID, Keys: p.keys},
		"no audience": {Issuer: issuer, Keys: p.keys},
		"no keys":     {Issuer: issuer, Audience: clientID},
	} {
		if _, err := v.Verify(context.Background(), tok, nonce); ReasonOf(err) != ReasonSetup {
			t.Errorf("%s: %v, want a setup error", name, err)
		}
	}
}

// A weak RSA key or an off-curve EC key in the JWKS isn't used.
func TestParseJWKRefusesWeakKeys(t *testing.T) {
	t.Parallel()
	small, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	ec := ecJWKOnce(t, "e1")
	ec["y"] = b64(bytes.Repeat([]byte{7}, 32))
	p384, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	for name, k := range map[string]map[string]any{
		"1024-bit RSA": rsaJWK("r", small),
		"off-curve EC": ec,
		"P-384":        {"kty": "EC", "kid": "p", "crv": "P-384", "x": b64(p384.X.Bytes()), "y": b64(p384.Y.Bytes())},
		"oct":          {"kty": "oct", "kid": "o", "k": b64([]byte("secret"))},
	} {
		b, _ := json.Marshal(k)
		var j jwk
		json.Unmarshal(b, &j)
		if _, ok := parseJWK(j); ok {
			t.Errorf("%s: parsed", name)
		}
	}
}
