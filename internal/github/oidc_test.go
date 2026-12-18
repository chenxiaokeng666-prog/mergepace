package github

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/integration"
	"github.com/mergepace/mergepace/internal/integration/safehttp"
)

// oidcFake is an identity token issuer and the GitHub API, on one TLS
// test server.
type oidcFake struct {
	srv   *httptest.Server
	mu    sync.Mutex
	keys  map[string]*rsa.PrivateKey // published keys
	reads atomic.Int32               // JWKS reads
	down  atomic.Bool                // the JWKS address fails
	users atomic.Int32               // /users/ reads
	now   time.Time
}

func newKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func newOIDCFake(t *testing.T) (*oidcFake, *IDTokens) {
	t.Helper()
	f := &oidcFake{keys: map[string]*rsa.PrivateKey{"k1": newKey(t)}, now: time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/jwks":
			f.reads.Add(1)
			if f.down.Load() {
				http.Error(w, "down", http.StatusServiceUnavailable)
				return
			}
			f.mu.Lock()
			var set struct {
				Keys []map[string]string `json:"keys"`
			}
			for kid, k := range f.keys {
				set.Keys = append(set.Keys, map[string]string{"kty": "RSA", "kid": kid, "alg": "RS256", "use": "sig",
					"n": base64.RawURLEncoding.EncodeToString(k.N.Bytes()),
					"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(k.E)).Bytes())})
			}
			f.mu.Unlock()
			json.NewEncoder(w).Encode(set)
		case "/users/renamed[bot]":
			f.users.Add(1)
			w.Write([]byte(`{"login": "someone-else", "id": 778}`))
		case "/users/mergepace[bot]":
			f.users.Add(1)
			w.Write([]byte(`{"login": "mergepace[bot]", "id": 777}`))
		case "/repos/acme/app":
			w.Write([]byte(`{"id": 4242, "full_name": "acme/app", "default_branch": "main", "owner": {"login": "acme", "id": 99}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	u, _ := url.Parse(f.srv.URL)
	addr := netip.MustParseAddr(u.Hostname())
	pool := x509.NewCertPool()
	pool.AddCert(f.srv.Certificate())
	ids := &IDTokens{
		Issuers:  []string{f.srv.URL},
		Audience: "https://mergepace.example.com",
		Host:     "github.com",
		HTTP: &integration.Client{Name: "github", Retries: -1, Now: f.clock,
			HTTP: &safehttp.Client{TLS: &tls.Config{RootCAs: pool}, AllowAddr: func(a netip.Addr) bool { return a == addr }}},
		GitHub:   &Client{BaseURL: f.srv.URL, HTTP: f.srv.Client()},
		BotLogin: func(context.Context) string { return "mergepace[bot]" },
		Now:      f.clock,
	}
	return f, ids
}

func (f *oidcFake) clock() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *oidcFake) advance(d time.Duration) {
	f.mu.Lock()
	f.now = f.now.Add(d)
	f.mu.Unlock()
}

// goodClaims are a token of the run Mergepace started.
func (f *oidcFake) goodClaims() map[string]any {
	now := f.clock()
	return map[string]any{
		"iss": f.srv.URL, "aud": "https://mergepace.example.com", "sub": "repo:acme/app:ref:refs/heads/main",
		"iat": now.Unix(), "nbf": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(), "jti": "jti-1",
		"repository": "acme/app", "repository_id": "4242", "repository_owner": "acme", "repository_owner_id": "99",
		"run_id": "9001", "run_attempt": "1", "actor": "mergepace[bot]", "actor_id": "777", "event_name": "workflow_dispatch",
		"ref": "refs/heads/main", "workflow_ref": "acme/app/.github/workflows/mergepace.yml@refs/heads/main",
		"job_workflow_ref": "acme/app/.github/workflows/mergepace.yml@refs/heads/main",
	}
}

// sign makes a token of claims, signed with key kid (alg RS256 unless
// head says otherwise).
func sign(t *testing.T, key *rsa.PrivateKey, kid string, claims map[string]any) string {
	t.Helper()
	h, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": kid})
	b, _ := json.Marshal(claims)
	in := base64.RawURLEncoding.EncodeToString(h) + "." + base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(in))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return in + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestIDTokensGood(t *testing.T) {
	f, ids := newOIDCFake(t)
	job, err := ids.Check(context.Background(), sign(t, f.keys["k1"], "k1", f.goodClaims()))
	if err != nil {
		t.Fatal(err)
	}
	want := agenttoken.CIJob{TokenID: f.srv.URL + "|jti-1", Expires: f.clock().Add(5 * time.Minute), Host: "github.com",
		RepoID: "4242", OwnerID: "99", RunID: "9001", ByMergepace: true, Workflow: "mergepace.yml", Branch: "main"}
	if job != want {
		t.Fatalf("Check = %+v\nwant %+v", job, want)
	}
	// The keys are kept: a second token reads nothing.
	c := f.goodClaims()
	c["jti"] = "jti-2"
	if _, err := ids.Check(context.Background(), sign(t, f.keys["k1"], "k1", c)); err != nil {
		t.Fatal(err)
	}
	if n := f.reads.Load(); n != 1 {
		t.Fatalf("keys read %d times, want 1", n)
	}
	// An audience list naming this server works; a trailing slash doesn't matter.
	c["aud"] = []string{"other", "https://mergepace.example.com/"}
	if _, err := ids.Check(context.Background(), sign(t, f.keys["k1"], "k1", c)); err != nil {
		t.Fatalf("audience list: %v", err)
	}
}

func TestIDTokensRefused(t *testing.T) {
	f, ids := newOIDCFake(t)
	other := newKey(t)
	cases := []struct {
		name string
		edit func(c map[string]any)
		key  *rsa.PrivateKey
		want error
	}{
		{"wrong audience", func(c map[string]any) { c["aud"] = "https://other.example.com" }, nil, ErrIDTokenAud},
		{"no audience", func(c map[string]any) { delete(c, "aud") }, nil, ErrIDTokenAud},
		{"expired", func(c map[string]any) { c["exp"] = f.clock().Add(-time.Second).Unix() }, nil, ErrIDTokenExpired},
		{"no expiry", func(c map[string]any) { delete(c, "exp") }, nil, ErrIDTokenExpired},
		{"not valid yet", func(c map[string]any) { c["nbf"] = f.clock().Add(10 * time.Minute).Unix() }, nil, ErrIDTokenExpired},
		{"issuer not configured", func(c map[string]any) { c["iss"] = "https://evil.example.com" }, nil, ErrIDTokenIssuer},
		{"signed with another key", func(map[string]any) {}, other, ErrIDTokenSig},
		{"no token ID", func(c map[string]any) { delete(c, "jti") }, nil, ErrIDToken},
		{"repository by name only", func(c map[string]any) { delete(c, "repository_id") }, nil, ErrIDToken},
		{"no run", func(c map[string]any) { c["run_id"] = "" }, nil, ErrIDToken},
	}
	for _, tc := range cases {
		c := f.goodClaims()
		tc.edit(c)
		key := tc.key
		if key == nil {
			key = f.keys["k1"]
		}
		if _, err := ids.Check(context.Background(), sign(t, key, "k1", c)); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, err, tc.want)
		}
	}
	// Not RS256, or not a token at all.
	good := sign(t, f.keys["k1"], "k1", f.goodClaims())
	parts := strings.Split(good, ".")
	none := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","kid":"k1"}`)) + "." + parts[1] + "."
	hs := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","kid":"k1"}`)) + "." + parts[1] + "." + parts[2]
	for _, tok := range []string{"", "x.y", none, hs, parts[0] + "." + parts[1] + ".!!", strings.Repeat("a", 9000)} {
		if _, err := ids.Check(context.Background(), tok); err == nil {
			t.Errorf("token %.40q was accepted", tok)
		}
	}
	// None of the refusals holds the token.
	if _, err := ids.Check(context.Background(), sign(t, other, "k1", f.goodClaims())); err != nil && strings.Contains(err.Error(), parts[1][:20]) {
		t.Fatal("an error holds the token")
	}
}

func TestIDTokensHandStarted(t *testing.T) {
	f, ids := newOIDCFake(t)
	for name, edit := range map[string]func(c map[string]any){
		"started by a person": func(c map[string]any) { c["actor"], c["actor_id"] = "octo", "12" },
		"run again by hand":   func(c map[string]any) { c["run_attempt"] = "2" },
		"another event":       func(c map[string]any) { c["event_name"] = "push" },
		"no actor":            func(c map[string]any) { delete(c, "actor_id") },
		"bot login, other ID": func(c map[string]any) { c["actor_id"] = "778" },
	} {
		c := f.goodClaims()
		edit(c)
		job, err := ids.Check(context.Background(), sign(t, f.keys["k1"], "k1", c))
		if err != nil || job.ByMergepace {
			t.Errorf("%s: %+v, %v; want a job not started by Mergepace", name, job, err)
		}
	}
	// Without the App's bot account known, no run counts as Mergepace's.
	ids.BotLogin = func(context.Context) string { return "" }
	job, err := ids.Check(context.Background(), sign(t, f.keys["k1"], "k1", f.goodClaims()))
	if err != nil || job.ByMergepace {
		t.Fatalf("no bot login: %+v, %v", job, err)
	}
}

func TestIDTokensWorkflowRef(t *testing.T) {
	f, ids := newOIDCFake(t)
	for ref, want := range map[string][2]string{
		"acme/app/.github/workflows/mergepace.yml@refs/heads/main":     {"mergepace.yml", "main"},
		"acme/app/.github/workflows/mergepace.yml@refs/heads/feature":  {"mergepace.yml", "feature"},
		"other/lib/.github/workflows/mergepace.yml@refs/heads/main":    {"", ""}, // another repository's workflow
		"acme/app/.github/workflows/sub/mergepace.yml@refs/heads/main": {"", ""},
		"acme/app/.github/workflows/mergepace.yml@refs/tags/v1":        {"", ""},
		"acme/app/.github/workflows/mergepace.yml":                     {"", ""},
	} {
		c := f.goodClaims()
		c["workflow_ref"] = ref
		// job_workflow_ref is never used: a reusable workflow can't stand in.
		c["job_workflow_ref"] = "acme/app/.github/workflows/mergepace.yml@refs/heads/main"
		job, err := ids.Check(context.Background(), sign(t, f.keys["k1"], "k1", c))
		if err != nil || job.Workflow != want[0] || job.Branch != want[1] {
			t.Errorf("%s: %q %q, %v; want %q %q", ref, job.Workflow, job.Branch, err, want[0], want[1])
		}
	}
}

func TestIDTokensUnknownKeyRefreshLimit(t *testing.T) {
	f, ids := newOIDCFake(t)
	ctx := context.Background()
	if _, err := ids.Check(ctx, sign(t, f.keys["k1"], "k1", f.goodClaims())); err != nil {
		t.Fatal(err)
	}
	// The issuer starts signing with a new key.
	k2 := newKey(t)
	f.mu.Lock()
	f.keys["k2"] = k2
	f.mu.Unlock()
	// A key ID not seen yet reads the keys again, but not within a minute
	// of the last read: a burst of unknown key IDs makes no burst of reads.
	f.advance(2 * time.Minute)
	if _, err := ids.Check(ctx, sign(t, k2, "k2", f.goodClaims())); err != nil {
		t.Fatalf("new key: %v", err)
	}
	if n := f.reads.Load(); n != 2 {
		t.Fatalf("keys read %d times, want 2", n)
	}
	for range 5 {
		if _, err := ids.Check(ctx, sign(t, k2, "k3", f.goodClaims())); !errors.Is(err, ErrIDTokenKey) {
			t.Fatalf("unknown key: %v, want ErrIDTokenKey", err)
		}
	}
	if n := f.reads.Load(); n != 2 {
		t.Fatalf("keys read %d times after a burst of unknown key IDs, want 2", n)
	}
	f.advance(30 * time.Second)
	ids.Check(ctx, sign(t, k2, "k3", f.goodClaims()))
	if n := f.reads.Load(); n != 2 {
		t.Fatalf("keys read again within a minute (%d reads)", n)
	}
	f.advance(31 * time.Second)
	ids.Check(ctx, sign(t, k2, "k3", f.goodClaims()))
	if n := f.reads.Load(); n != 3 {
		t.Fatalf("keys not read again after a minute (%d reads)", n)
	}
	// Known keys still work meanwhile.
	if _, err := ids.Check(ctx, sign(t, f.keys["k1"], "k1", f.goodClaims())); err != nil {
		t.Fatal(err)
	}
}

func TestIDTokensKeysUnreadable(t *testing.T) {
	f, ids := newOIDCFake(t)
	f.srv.Close()
	if _, err := ids.Check(context.Background(), sign(t, f.keys["k1"], "k1", f.goodClaims())); !errors.Is(err, ErrKeysUnreadable) {
		t.Fatalf("issuer down: %v, want ErrKeysUnreadable", err)
	}
	var ce *agenttoken.CIError
	if _, err := ids.Check(context.Background(), sign(t, f.keys["k1"], "k1", f.goodClaims())); !errors.As(err, &ce) || !ce.TryLater {
		t.Fatalf("issuer down: %v, want a CIError to try later", err)
	}
}

func TestIDTokensOldKeysWhileIssuerDown(t *testing.T) {
	f, ids := newOIDCFake(t)
	ctx := context.Background()
	if _, err := ids.Check(ctx, sign(t, f.keys["k1"], "k1", f.goodClaims())); err != nil {
		t.Fatal(err)
	}
	// The issuer goes down: the keys last read keep working for a while.
	f.down.Store(true)
	f.advance(2 * time.Hour)
	if _, err := ids.Check(ctx, sign(t, f.keys["k1"], "k1", f.goodClaims())); err != nil {
		t.Fatalf("issuer down for 2 hours: %v, want the old key used", err)
	}
	f.advance(KeysMaxAge - 2*time.Hour - time.Minute)
	if _, err := ids.Check(ctx, sign(t, f.keys["k1"], "k1", f.goodClaims())); err != nil {
		t.Fatalf("issuer down just under KeysMaxAge: %v, want the old key used", err)
	}
	// Not past KeysMaxAge.
	f.advance(2 * time.Minute)
	var ce *agenttoken.CIError
	if _, err := ids.Check(ctx, sign(t, f.keys["k1"], "k1", f.goodClaims())); !errors.Is(err, ErrKeysUnreadable) || !errors.As(err, &ce) || !ce.TryLater {
		t.Fatalf("issuer down past KeysMaxAge: %v, want ErrKeysUnreadable (try later)", err)
	}
	// Within KeysRefreshEvery of that try, still refused.
	if _, err := ids.Check(ctx, sign(t, f.keys["k1"], "k1", f.goodClaims())); !errors.Is(err, ErrKeysUnreadable) {
		t.Fatalf("issuer down past KeysMaxAge, again: %v, want ErrKeysUnreadable", err)
	}
	// Back up: read again and used.
	f.down.Store(false)
	f.advance(2 * time.Minute)
	if _, err := ids.Check(ctx, sign(t, f.keys["k1"], "k1", f.goodClaims())); err != nil {
		t.Fatalf("issuer back: %v", err)
	}
}

func TestIDTokensBotMissCached(t *testing.T) {
	f, ids := newOIDCFake(t)
	ids.BotLogin = func(context.Context) string { return "renamed[bot]" }
	ctx := context.Background()
	for range 3 {
		j, err := ids.Check(ctx, sign(t, f.keys["k1"], "k1", f.goodClaims()))
		if err != nil {
			t.Fatal(err)
		}
		if j.ByMergepace {
			t.Fatal("a run counted as Mergepace's though GitHub gave another account for the bot")
		}
	}
	if n := f.users.Load(); n != 1 {
		t.Fatalf("bot account read %d times, want 1 (the miss kept)", n)
	}
	f.advance(BotMissFor)
	if _, err := ids.Check(ctx, sign(t, f.keys["k1"], "k1", f.goodClaims())); err != nil {
		t.Fatal(err)
	}
	if n := f.users.Load(); n != 2 {
		t.Fatalf("bot account read %d times after BotMissFor, want 2", n)
	}
}

// A full miss cache forgets its oldest miss only, not all of them.
func TestIDTokensBotMissEvictsOldest(t *testing.T) {
	ids := &IDTokens{}
	start := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	for i := range maxBotMiss {
		ids.rememberBotMissLocked(fmt.Sprintf("bot-%d[bot]", i), start.Add(time.Duration(i)*time.Second))
	}
	// Seen again: kept, nothing forgotten.
	ids.rememberBotMissLocked("bot-0[bot]", start.Add(time.Minute))
	if len(ids.botMiss) != maxBotMiss {
		t.Fatalf("%d misses kept, want %d", len(ids.botMiss), maxBotMiss)
	}
	ids.rememberBotMissLocked("new[bot]", start.Add(2*time.Minute))
	if len(ids.botMiss) != maxBotMiss {
		t.Fatalf("%d misses kept, want %d", len(ids.botMiss), maxBotMiss)
	}
	if _, ok := ids.botMiss["bot-1[bot]"]; ok {
		t.Fatal("the oldest miss was kept")
	}
	for _, l := range []string{"bot-0[bot]", "bot-2[bot]", "bot-9[bot]", "new[bot]"} {
		if _, ok := ids.botMiss[l]; !ok {
			t.Fatalf("miss %s was forgotten", l)
		}
	}
}

func TestIDTokensRepo(t *testing.T) {
	_, ids := newOIDCFake(t)
	r, err := ids.Repo(context.Background(), "acme/app")
	if err != nil || r != (agenttoken.CIRepo{Host: "github.com", ID: "4242", OwnerID: "99", DefaultBranch: "main"}) {
		t.Fatalf("Repo = %+v, %v", r, err)
	}
	var ce *agenttoken.CIError
	for _, name := range []string{"acme/gone", "../x", "nope"} {
		if _, err := ids.Repo(context.Background(), name); !errors.As(err, &ce) || !ce.NoRepo {
			t.Errorf("Repo(%q): %v, want NoRepo", name, err)
		}
	}
}

func TestIssuers(t *testing.T) {
	t.Setenv(IssuersEnv, "")
	if got := Issuers("https://api.github.com"); len(got) != 1 || got[0] != "https://token.actions.githubusercontent.com" {
		t.Fatalf("github.com: %v", got)
	}
	if got := Issuers("https://ghe.example.com/api/v3"); len(got) != 1 || got[0] != "https://ghe.example.com/_services/token" {
		t.Fatalf("Enterprise Server: %v", got)
	}
	t.Setenv(IssuersEnv, " https://token.actions.githubusercontent.com/acme/ , http://plain.example.com,")
	if got := Issuers("https://api.github.com"); len(got) != 1 || got[0] != "https://token.actions.githubusercontent.com/acme" {
		t.Fatalf("configured: %v", got)
	}
}
