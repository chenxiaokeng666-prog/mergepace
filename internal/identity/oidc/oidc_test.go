package oidc

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/identity"
	"github.com/mergepace/mergepace/internal/integration"
	"github.com/mergepace/mergepace/internal/integration/idtoken"
	"github.com/mergepace/mergepace/internal/integration/integrationtest"
)

const (
	clientID = "mergepace-app"
	redirect = "https://mergepace.example/auth/company/callback"
	tenantA  = "11111111-aaaa-4aaa-8aaa-111111111111"
	tenantB  = "22222222-bbbb-4bbb-8bbb-222222222222"
)

// key signs the fake provider's ID tokens.
var key = func() *ecdsa.PrivateKey {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	return k
}()

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// mint signs claims as an ES256 ID token with the fake's key.
func mint(claims map[string]any) string {
	head, _ := json.Marshal(map[string]string{"alg": "ES256", "kid": "k1", "typ": "JWT"})
	body, _ := json.Marshal(claims)
	signed := b64(head) + "." + b64(body)
	sum := sha256.Sum256([]byte(signed))
	r, s, err := ecdsa.Sign(rand.Reader, key, sum[:])
	if err != nil {
		panic(err)
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return signed + "." + b64(sig)
}

func jwks() string {
	pub, _ := key.PublicKey.Bytes() // 0x04 || X || Y
	return fmt.Sprintf(`{"keys":[{"kty":"EC","crv":"P-256","alg":"ES256","kid":"k1","x":%q,"y":%q}]}`, b64(pub[1:33]), b64(pub[33:]))
}

// provider is a fake OpenID Connect provider at f.URL + "/co".
type provider struct {
	f *integrationtest.Fake
	// docIssuer is the issuer the discovery document names; f.URL + "/co"
	// when "".
	docIssuer string
	// doc, when set, changes the discovery document before it is sent.
	doc func(d map[string]any)
	// claims makes the ID token's claims for the nonce the sign-in sent;
	// nil sends no ID token.
	claims func(nonce string) map[string]any
	// tokenQuery is added to the token address (the kit's marker).
	tokenQuery string

	mu        sync.Mutex
	nonce     string // the nonce of the latest sign-in link
	discovery atomic.Int32
	forms     []url.Values
}

func (p *provider) issuer() string { return p.f.URL + "/co" }

func (p *provider) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/co/.well-known/openid-configuration":
		p.discovery.Add(1)
		iss := p.docIssuer
		if iss == "" {
			iss = p.issuer()
		}
		d := map[string]any{
			"issuer": iss, "authorization_endpoint": p.issuer() + "/authorize",
			"token_endpoint": p.issuer() + "/token" + p.tokenQuery, "jwks_uri": p.issuer() + "/keys",
		}
		if p.doc != nil {
			p.doc(d)
		}
		json.NewEncoder(w).Encode(d)
	case "/co/token":
		b, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(b))
		p.mu.Lock()
		p.forms = append(p.forms, form)
		nonce := p.nonce
		p.mu.Unlock()
		if form.Get("grant_type") != "authorization_code" || form.Get("code") != "the-code" || form.Get("code_verifier") == "" {
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"error":"invalid_grant"}`)
			return
		}
		a := map[string]any{"access_token": "at-1", "token_type": "Bearer", "expires_in": 3600}
		if p.claims != nil {
			a["id_token"] = mint(p.claims(nonce))
		}
		json.NewEncoder(w).Encode(a)
	case "/co/keys":
		io.WriteString(w, jwks())
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// person is a good ID token's claims for the provider's issuer.
func (p *provider) person(nonce string) map[string]any {
	now := p.f.Client.Now()
	return map[string]any{
		"iss": p.issuer(), "aud": clientID, "sub": "subject-1", "nonce": nonce,
		"iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
		"name": "Ana Lima", "email": "ana@example.com", "groups": []string{"g2", "g1", "g2"},
	}
}

// start starts a fake provider and a Provider for it with settings s
// (Issuer filled in when empty).
func start(t *testing.T, s Settings) (*provider, *Provider) {
	t.Helper()
	f := integrationtest.Start(t, spec)
	fp := &provider{f: f}
	fp.claims = fp.person
	f.Serve(fp.serve)
	if s.Issuer == "" {
		s.Issuer = fp.issuer()
	}
	if s.ClientID == "" {
		s.ClientID = clientID
	}
	k := &Kind{Client: f.Client}
	p := k.Provider(s, func(context.Context) (string, error) { return f.Secret, nil }, redirect)
	return fp, p
}

// signIn runs a whole sign-in: the link, then the person's return.
func signIn(t *testing.T, fp *provider, p *Provider) (Identity, error) {
	t.Helper()
	pending := NewPending()
	link, err := p.SignInLink(context.Background(), pending)
	if err != nil {
		return Identity{}, err
	}
	u, _ := url.Parse(link)
	fp.mu.Lock()
	fp.nonce = u.Query().Get("nonce")
	fp.mu.Unlock()
	return p.Finish(context.Background(), pending, u.Query().Get("state"), "the-code")
}

func TestKit(t *testing.T) {
	t.Parallel()
	integrationtest.Run(t, (&Kind{}).Spec(), func(t *testing.T, f *integrationtest.Fake) integrationtest.Call {
		fp := &provider{f: f, tokenQuery: "?m=" + f.Marker}
		fp.claims = fp.person
		f.Answer = fp.serve
		p := (&Kind{Client: f.Client}).Provider(Settings{Issuer: fp.issuer(), ClientID: clientID},
			func(context.Context) (string, error) { return f.Secret, nil }, redirect)
		return func(ctx context.Context) (string, error) {
			pending := Pending{State: "kit-state-0123456789abcdef", Verifier: strings.Repeat("v", 43), Nonce: "kit-nonce-0123456789"}
			fp.mu.Lock()
			fp.nonce = pending.Nonce
			fp.mu.Unlock()
			if _, err := p.SignInLink(ctx, pending); err != nil {
				return "", err
			}
			id, err := p.Finish(ctx, pending, pending.State, "the-code")
			if err != nil {
				return "", err
			}
			return "Signed in as " + id.Name + ".", nil
		}
	})
}

func TestRegisters(t *testing.T) {
	t.Parallel()
	var r identity.Registry
	r.Register(&Kind{})
	k, ok := r.Lookup(Name)
	if !ok || k.Spec().Area != integration.AreaIdentity {
		t.Fatalf("lookup %q: %v %v", Name, k, ok)
	}
}

func TestSignInLink(t *testing.T) {
	t.Parallel()
	fp, p := start(t, Settings{})
	pending := NewPending()
	link, err := p.SignInLink(context.Background(), pending)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(link)
	if got := u.Scheme + "://" + u.Host + u.Path; got != fp.issuer()+"/authorize" {
		t.Errorf("link goes to %s, want the provider's sign-in page", got)
	}
	q := u.Query()
	for k, v := range map[string]string{
		"client_id": clientID, "redirect_uri": redirect, "scope": "openid profile email", "response_type": "code",
		"state": pending.State, "nonce": pending.Nonce, "code_challenge_method": "S256",
	} {
		if q.Get(k) != v {
			t.Errorf("%s = %q, want %q", k, q.Get(k), v)
		}
	}
	if strings.Contains(link, pending.Verifier) || strings.Contains(link, fp.f.Secret) {
		t.Error("the link holds the verifier or the client secret")
	}
	// The discovery document is read once, not on every sign-in.
	if _, err := p.SignInLink(context.Background(), NewPending()); err != nil {
		t.Fatal(err)
	}
	if n := fp.discovery.Load(); n != 1 {
		t.Errorf("discovery read %d times for two sign-ins, want 1", n)
	}
	// No nonce: refused before anything is read.
	_, p2 := start(t, Settings{})
	if _, err := p2.SignInLink(context.Background(), Pending{State: pending.State, Verifier: pending.Verifier}); ReasonOf(err) != ReasonSetup {
		t.Errorf("no nonce: %v, want refused", err)
	}
}

func TestFinish(t *testing.T) {
	t.Parallel()
	fp, p := start(t, Settings{})
	id, err := signIn(t, fp, p)
	if err != nil {
		t.Fatal(err)
	}
	want := Identity{Issuer: fp.issuer(), Subject: "subject-1", Name: "Ana Lima", Groups: Groups{Known: true, IDs: []string{"g1", "g2"}}}
	if id.Issuer != want.Issuer || id.Subject != want.Subject || id.Tenant != "" || id.Name != want.Name ||
		!id.Groups.Known || !slices.Equal(id.Groups.IDs, want.Groups.IDs) {
		t.Errorf("identity %+v, want %+v", id, want)
	}
	fp.mu.Lock()
	form := fp.forms[0]
	fp.mu.Unlock()
	if form.Get("client_secret") != fp.f.Secret || form.Get("redirect_uri") != redirect || len(form.Get("code_verifier")) != 43 {
		t.Errorf("code exchange sent %v", form.Encode() != "")
	}
}

func TestFinishRefused(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("state", func(t *testing.T) {
		t.Parallel()
		fp, p := start(t, Settings{})
		pending := NewPending()
		for name, state := range map[string]string{"another": NewPending().State, "none": ""} {
			if _, err := p.Finish(ctx, pending, state, "the-code"); ReasonOf(err) != ReasonState {
				t.Errorf("%s state: %v, want refused", name, err)
			}
		}
		if _, err := p.Finish(ctx, Pending{}, "", "the-code"); ReasonOf(err) != ReasonState {
			t.Errorf("no pending sign-in: %v, want refused", err)
		}
		if n := fp.discovery.Load(); n != 0 {
			t.Errorf("a refused state read the provider %d times", n)
		}
	})

	t.Run("nonce", func(t *testing.T) {
		t.Parallel()
		fp, p := start(t, Settings{})
		fp.claims = func(string) map[string]any { return fp.person("another-sign-in-nonce") }
		_, err := signIn(t, fp, p)
		if ReasonOf(err) != ReasonToken || idtoken.ReasonOf(err) != idtoken.ReasonNonce {
			t.Errorf("another sign-in's token: %v, want refused for its nonce", err)
		}
	})

	t.Run("audience", func(t *testing.T) {
		t.Parallel()
		fp, p := start(t, Settings{})
		fp.claims = func(n string) map[string]any { c := fp.person(n); c["aud"] = "another-app"; return c }
		if _, err := signIn(t, fp, p); idtoken.ReasonOf(err) != idtoken.ReasonAudience {
			t.Errorf("another app's token: %v, want refused", err)
		}
	})

	t.Run("no ID token", func(t *testing.T) {
		t.Parallel()
		fp, p := start(t, Settings{})
		fp.claims = nil
		if _, err := signIn(t, fp, p); ReasonOf(err) != ReasonNoIDToken {
			t.Errorf("no ID token: %v, want refused", err)
		}
	})

	t.Run("refused code", func(t *testing.T) {
		t.Parallel()
		_, p := start(t, Settings{})
		pending := NewPending()
		if _, err := p.Finish(ctx, pending, pending.State, "a-wrong-code"); ReasonOf(err) != ReasonProvider {
			t.Errorf("a refused code: %v, want refused", err)
		}
	})

	t.Run("discovery", func(t *testing.T) {
		t.Parallel()
		for name, change := range map[string]func(fp *provider){
			"another issuer": func(fp *provider) { fp.docIssuer = "https://elsewhere.example/co" },
			"no issuer":      func(fp *provider) { fp.doc = func(d map[string]any) { delete(d, "issuer") } },
			"http token address": func(fp *provider) {
				fp.doc = func(d map[string]any) { d["token_endpoint"] = "http://example.com/token" }
			},
			"no keys address":      func(fp *provider) { fp.doc = func(d map[string]any) { delete(d, "jwks_uri") } },
			"placeholder on other": func(fp *provider) { fp.docIssuer = "https://elsewhere.example/{tenantid}/v2" },
		} {
			fp, p := start(t, Settings{})
			change(fp)
			if _, err := signIn(t, fp, p); ReasonOf(err) != ReasonDiscovery {
				t.Errorf("%s: %v, want the discovery document refused", name, err)
			}
			// A document that can't be used isn't read again at once.
			if _, err := signIn(t, fp, p); ReasonOf(err) != ReasonDiscovery || fp.discovery.Load() != 1 {
				t.Errorf("%s: read %d times, err %v; want one read", name, fp.discovery.Load(), err)
			}
		}
	})

	t.Run("setup", func(t *testing.T) {
		t.Parallel()
		for name, s := range map[string]Settings{
			"http issuer":     {Issuer: "http://example.com/co"},
			"private issuer":  {Issuer: "https://10.0.0.1/co"},
			"bad tenant":      {Tenants: []string{"not a tenant"}},
			"bad domain":      {Domains: []string{"@example.com"}},
			"bad group claim": {GroupClaim: "groups and more"},
		} {
			fp, p := start(t, s)
			if _, err := signIn(t, fp, p); ReasonOf(err) != ReasonSetup {
				t.Errorf("%s: %v, want refused", name, err)
			}
			if n := fp.discovery.Load(); n != 0 {
				t.Errorf("%s: read the provider %d times", name, n)
			}
		}
	})
}

func TestTenants(t *testing.T) {
	t.Parallel()
	// A sign-in that serves several companies: its discovery document
	// names the issuer with the tenant placeholder.
	multi := func(t *testing.T, tenants []string, claims func(fp *provider, nonce string) map[string]any) (Identity, error) {
		t.Helper()
		fp, p := start(t, Settings{Tenants: tenants})
		fp.docIssuer = fp.f.URL + "/{tenantid}/v2.0"
		fp.claims = func(n string) map[string]any { return claims(fp, n) }
		return signIn(t, fp, p)
	}
	of := func(tid string) func(fp *provider, nonce string) map[string]any {
		return func(fp *provider, nonce string) map[string]any {
			c := fp.person(nonce)
			c["iss"], c["tid"], c["oid"] = fp.f.URL+"/"+tid+"/v2.0", tid, "object-"+tid
			return c
		}
	}

	id, err := multi(t, []string{tenantA}, of(tenantA))
	if err != nil {
		t.Fatal(err)
	}
	if id.Tenant != tenantA || id.Subject != "object-"+tenantA || !strings.HasSuffix(id.Issuer, "/"+tenantA+"/v2.0") {
		t.Errorf("identity %+v: want keyed by the tenant's issuer and the object ID", id)
	}
	// The tenant is matched without regard to case.
	if _, err := multi(t, []string{strings.ToUpper(tenantA)}, of(tenantA)); err != nil {
		t.Errorf("tenant in capitals: %v", err)
	}

	if _, err := multi(t, []string{tenantA}, of(tenantB)); ReasonOf(err) != ReasonTenant {
		t.Errorf("a tenant not allowed: %v, want refused", err)
	}
	// A token whose tenant claim and issuer disagree: checked against its
	// tenant's issuer, so refused.
	_, err = multi(t, []string{tenantA}, func(fp *provider, nonce string) map[string]any {
		c := of(tenantA)(fp, nonce)
		c["iss"] = fp.f.URL + "/" + tenantB + "/v2.0"
		return c
	})
	if idtoken.ReasonOf(err) != idtoken.ReasonIssuer {
		t.Errorf("tenant and issuer disagree: %v, want refused for its issuer", err)
	}
	if _, err := multi(t, []string{tenantA}, func(fp *provider, nonce string) map[string]any {
		c := of(tenantA)(fp, nonce)
		delete(c, "tid")
		return c
	}); ReasonOf(err) != ReasonTenant {
		t.Errorf("no tenant claim: %v, want refused", err)
	}
	if _, err := multi(t, []string{tenantA}, func(fp *provider, nonce string) map[string]any {
		c := of(tenantA)(fp, nonce)
		delete(c, "oid")
		return c
	}); ReasonOf(err) != ReasonSubject {
		t.Errorf("no object ID: %v, want refused", err)
	}
	// A placeholder issuer with no allowed tenants would let any company
	// in: refused, fail closed.
	if _, err := multi(t, nil, of(tenantA)); ReasonOf(err) != ReasonSetup {
		t.Errorf("several companies, no allowed tenants: %v, want refused", err)
	}

	// One tenant's own issuer, with allowed tenants: the tenant claim is
	// still checked.
	fp, p := start(t, Settings{Tenants: []string{tenantA}})
	fp.claims = func(n string) map[string]any { c := fp.person(n); c["tid"], c["oid"] = tenantB, "o"; return c }
	if _, err := signIn(t, fp, p); ReasonOf(err) != ReasonTenant {
		t.Errorf("one issuer, a tenant not allowed: %v, want refused", err)
	}
}

func TestDomains(t *testing.T) {
	t.Parallel()
	run := func(t *testing.T, domains []string, change func(c map[string]any)) (Identity, error) {
		t.Helper()
		fp, p := start(t, Settings{Domains: domains})
		fp.claims = func(n string) map[string]any { c := fp.person(n); change(c); return c }
		return signIn(t, fp, p)
	}
	for name, tc := range map[string]struct {
		change  func(c map[string]any)
		allowed bool
	}{
		"hosted domain":                 {func(c map[string]any) { c["hd"] = "Example.com" }, true},
		"another hosted domain":         {func(c map[string]any) { c["hd"] = "other.example" }, false},
		"hosted domain wins over email": {func(c map[string]any) { c["hd"] = "other.example"; c["email_verified"] = true }, false},
		"verified email":                {func(c map[string]any) { c["email_verified"] = true }, true},
		"verified email as text":        {func(c map[string]any) { c["email_verified"] = "true" }, true},
		"email not verified":            {func(c map[string]any) { c["email_verified"] = false }, false},
		"email with no word on it":      {func(c map[string]any) {}, false},
		"verified email elsewhere":      {func(c map[string]any) { c["email_verified"] = true; c["email"] = "ana@other.example" }, false},
		"subdomain":                     {func(c map[string]any) { c["hd"] = "eng.example.com" }, false},
		"no domain at all":              {func(c map[string]any) { delete(c, "email") }, false},
	} {
		_, err := run(t, []string{"example.com"}, tc.change)
		if tc.allowed && err != nil {
			t.Errorf("%s: %v, want allowed", name, err)
		}
		if !tc.allowed && ReasonOf(err) != ReasonDomain {
			t.Errorf("%s: %v, want refused for its domain", name, err)
		}
	}
	// No allowed domains: everyone the provider signs in.
	if _, err := run(t, nil, func(c map[string]any) { c["hd"] = "other.example" }); err != nil {
		t.Errorf("no allowed domains: %v", err)
	}
}

func TestGroups(t *testing.T) {
	t.Parallel()
	many := make([]string, MaxGroups+1)
	for i := range many {
		many[i] = fmt.Sprint("g", i)
	}
	for name, tc := range map[string]struct {
		claim  string
		change func(c map[string]any)
		want   Groups
	}{
		"listed": {"", func(c map[string]any) {}, Groups{Known: true, IDs: []string{"g1", "g2"}}},
		"empty list": {"", func(c map[string]any) { c["groups"] = []string{} },
			Groups{Known: true, IDs: []string{}}},
		"overage claim": {"", func(c map[string]any) {
			delete(c, "groups")
			c["_claim_names"] = map[string]any{"groups": "src1"}
			c["_claim_sources"] = map[string]any{"src1": map[string]any{"endpoint": "https://graph.example/x"}}
		}, Groups{}},
		"overage with some listed": {"", func(c map[string]any) { c["_claim_names"] = map[string]any{"groups": "src1"} }, Groups{}},
		"has groups":               {"", func(c map[string]any) { delete(c, "groups"); c["hasgroups"] = true }, Groups{}},
		"missing":                  {"", func(c map[string]any) { delete(c, "groups") }, Groups{}},
		"not text":                 {"", func(c map[string]any) { c["groups"] = []any{"g1", 7} }, Groups{}},
		"too many":                 {"", func(c map[string]any) { c["groups"] = many }, Groups{}},
		"one as text":              {"", func(c map[string]any) { c["groups"] = "g9" }, Groups{Known: true, IDs: []string{"g9"}}},
		"own claim":                {"roles", func(c map[string]any) { c["roles"] = []string{"r1"} }, Groups{Known: true, IDs: []string{"r1"}}},
		"own claim, overage":       {"roles", func(c map[string]any) { c["_claim_names"] = map[string]any{"roles": "s"} }, Groups{}},
		"own claim missing":        {"roles", func(c map[string]any) {}, Groups{}},
	} {
		fp, p := start(t, Settings{GroupClaim: tc.claim})
		fp.claims = func(n string) map[string]any { c := fp.person(n); tc.change(c); return c }
		id, err := signIn(t, fp, p)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if id.Groups.Known != tc.want.Known || !slices.Equal(id.Groups.IDs, tc.want.IDs) {
			t.Errorf("%s: groups %+v, want %+v", name, id.Groups, tc.want)
		}
		if !tc.want.Known && id.Groups.IDs != nil {
			t.Errorf("%s: unknown groups came with IDs %v", name, id.Groups.IDs)
		}
	}
}

func TestDisplayName(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		claims map[string]any
		want   string
	}{
		"name":      {map[string]any{"name": "Ana  Lima", "email": "a@x"}, "Ana Lima"},
		"username":  {map[string]any{"name": "", "preferred_username": "ana@x"}, "ana@x"},
		"email":     {map[string]any{"email": "ana@x"}, "ana@x"},
		"control":   {map[string]any{"name": "Ana\nLima​"}, "AnaLima"},
		"too long":  {map[string]any{"name": strings.Repeat("é", maxName+5)}, strings.Repeat("é", maxName)},
		"none":      {map[string]any{}, ""},
		"not text":  {map[string]any{"name": 5, "email": "ana@x"}, "ana@x"},
		"only line": {map[string]any{"name": "\r\n"}, ""},
	} {
		if got := displayName(tc.claims); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

func TestSettingsFrom(t *testing.T) {
	t.Parallel()
	s, err := SettingsFrom(map[string]string{
		OptionIssuer: "https://login.example.com/co", OptionClientID: clientID,
		OptionTenants: tenantA + "\n\n" + tenantB, OptionDomains: "example.com",
	})
	if err != nil {
		t.Fatal(err)
	}
	if s.Issuer != "https://login.example.com/co" || s.ClientID != clientID || !slices.Equal(s.Tenants, []string{tenantA, tenantB}) ||
		!slices.Equal(s.Domains, []string{"example.com"}) || s.GroupClaim != DefaultGroupClaim {
		t.Errorf("settings %+v", s)
	}
	for name, o := range map[string]map[string]string{
		"no issuer":       {OptionClientID: clientID},
		"no client ID":    {OptionIssuer: "https://login.example.com/co"},
		"issuer query":    {OptionIssuer: "https://login.example.com/co?x=1", OptionClientID: clientID},
		"private issuer":  {OptionIssuer: "https://192.168.0.1/co", OptionClientID: clientID},
		"bad tenant":      {OptionIssuer: "https://login.example.com/co", OptionClientID: clientID, OptionTenants: "a b"},
		"bad domain":      {OptionIssuer: "https://login.example.com/co", OptionClientID: clientID, OptionDomains: "https://example.com"},
		"unknown option":  {OptionIssuer: "https://login.example.com/co", OptionClientID: clientID, "secret": "x"},
		"client ID space": {OptionIssuer: "https://login.example.com/co", OptionClientID: "a b"},
	} {
		if _, err := SettingsFrom(o); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestNothingLeaks(t *testing.T) {
	t.Parallel()
	pending := NewPending()
	var logs bytes.Buffer
	slog.New(slog.NewTextHandler(&logs, nil)).Info("pending", "p", pending, "pp", &pending)
	slog.New(slog.NewJSONHandler(&logs, nil)).Info("pending", "p", pending)
	shown := fmt.Sprintf("%v %+v %#v %s %q %v", pending, pending, pending, pending, pending, &pending) + fmt.Sprint(pending) + logs.String()
	for _, s := range []string{pending.State, pending.Verifier, pending.Nonce} {
		if strings.Contains(shown, s) {
			t.Errorf("a Pending shows its values: %s", shown)
		}
	}

	// Refused sign-ins: no error holds the secret, the code, the
	// verifier, the nonce or the token.
	const code = "the-code"
	for name, change := range map[string]func(fp *provider){
		"wrong nonce": func(fp *provider) { fp.claims = func(string) map[string]any { return fp.person("x-nonce-0123456789") } },
		"expired": func(fp *provider) {
			fp.claims = func(n string) map[string]any { c := fp.person(n); c["exp"] = 1; return c }
		},
		"bad document": func(fp *provider) { fp.docIssuer = "https://elsewhere.example/co" },
	} {
		fp, p := start(t, Settings{Domains: []string{"example.com"}})
		change(fp)
		pending := NewPending()
		fp.nonce = pending.Nonce
		_, err := p.Finish(context.Background(), pending, pending.State, code)
		if err == nil {
			t.Errorf("%s: no error", name)
			continue
		}
		seen := fmt.Sprintf("%v | %+v", err, err)
		for _, s := range []string{fp.f.Secret, code, pending.Verifier, pending.Nonce, "at-1"} {
			if strings.Contains(seen, s) {
				t.Errorf("%s: the error holds %q: %s", name, s, seen)
			}
		}
		var e *Error
		if !errors.As(err, &e) {
			t.Errorf("%s: %T, want an *Error", name, err)
		}
	}
}

func TestDiscoveryReread(t *testing.T) {
	t.Parallel()
	fp, p := start(t, Settings{})
	var mu sync.Mutex
	now := time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC)
	fp.f.Client.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	advance := func(d time.Duration) { mu.Lock(); now = now.Add(d); mu.Unlock() }
	reads := func(want int32, when string) {
		t.Helper()
		if n := fp.discovery.Load(); n != want {
			t.Errorf("%s: discovery read %d times, want %d", when, n, want)
		}
	}
	if _, err := signIn(t, fp, p); err != nil {
		t.Fatal(err)
	}
	advance(DiscoveryMaxAge - time.Minute)
	if _, err := signIn(t, fp, p); err != nil {
		t.Fatal(err)
	}
	reads(1, "within a day")
	advance(2 * time.Minute)
	if _, err := signIn(t, fp, p); err != nil {
		t.Fatal(err)
	}
	reads(2, "after a day")

	// A document that can't be used: read again only after a minute, then
	// used once it is fixed.
	fp2, p2 := start(t, Settings{})
	fp2.f.Client.Now = fp.f.Client.Now
	fp2.docIssuer = "https://elsewhere.example/co"
	for range 2 {
		if _, err := signIn(t, fp2, p2); ReasonOf(err) != ReasonDiscovery {
			t.Fatalf("a document naming another issuer: %v", err)
		}
	}
	if n := fp2.discovery.Load(); n != 1 {
		t.Errorf("a bad document was read %d times at once, want 1", n)
	}
	fp2.docIssuer = ""
	advance(discoveryRetry)
	if _, err := signIn(t, fp2, p2); err != nil {
		t.Errorf("after the document was fixed and a minute passed: %v", err)
	}
}
