package bitbucket

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/mergepace/mergepace/internal/integration/oauthclient"
)

const (
	accessTok  = "bb-access-5e1f9c"
	refreshTok = "bb-refresh-8a2d47"
	secretTok  = "bb-client-secret-3c9e"
	verifier   = "vvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvv" // 43 characters
)

// signInFake is Bitbucket Cloud's sign-in as these tests play it: its token
// address and /2.0/user.
type signInFake struct {
	mu   sync.Mutex
	user func(w http.ResponseWriter, r *http.Request)
	// rotate answers a refresh with a new refresh token.
	rotate bool
	forms  []url.Values
	auth   []string
}

func (f *signInFake) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/site/oauth2/access_token":
		r.ParseForm()
		f.forms = append(f.forms, r.PostForm)
		// Bitbucket's token address as documented: the consumer's key and
		// secret as HTTP Basic. The body style is refused.
		if key, secret, ok := r.BasicAuth(); !ok || key != "key1" || secret != secretTok ||
			r.PostForm.Has("client_secret") || r.PostForm.Has("client_id") {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"error":"invalid_client","error_description":"no basic"}`)
			return
		}
		ref := refreshTok
		if r.PostForm.Get("grant_type") == "refresh_token" && !f.rotate {
			ref = r.PostForm.Get("refresh_token")
		}
		fmt.Fprintf(w, `{"access_token":%q,"refresh_token":%q,"token_type":"bearer","expires_in":7200,"scopes":"account"}`, accessTok, ref)
	case "/2.0/user":
		f.auth = append(f.auth, r.Header.Get("Authorization"))
		f.user(w, r)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// signInSetup starts f and an Adapter whose API and web addresses are it,
// on the client (and log) setup gives.
func signInSetup(t *testing.T, f *signInFake) (*Adapter, *syncBuffer) {
	t.Helper()
	base, logs := setup(t, &fake{})
	ts := httptest.NewTLSServer(http.HandlerFunc(f.serve))
	t.Cleanup(ts.Close)
	return New(Config{ID: "bb", API: ts.URL + "/2.0", Web: ts.URL, Client: base.client}), logs
}

// noSignInSecret fails when a token or the client secret shows in an error
// or the log.
func noSignInSecret(t *testing.T, logs *syncBuffer, err error) {
	t.Helper()
	seen := logs.String()
	if err != nil {
		seen += err.Error()
	}
	basic := base64.StdEncoding.EncodeToString([]byte("key1:" + secretTok))
	for _, s := range []string{accessTok, refreshTok, secretTok, basic} {
		if strings.Contains(seen, s) {
			t.Errorf("a secret shows in an error or the log: %q", seen)
		}
	}
}

func userAnswer(body string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, body) }
}

func TestSignInConfig(t *testing.T) {
	t.Parallel()
	a := New(Config{ID: "bb"})
	app := SignInApp{ClientID: "key1", RedirectURL: "https://mp.example/auth/callback"}
	c := a.SignIn(app)
	if c.AuthorizeURL != "https://bitbucket.org/site/oauth2/authorize" || c.TokenURL != "https://bitbucket.org/site/oauth2/access_token" {
		t.Errorf("addresses = %q, %q", c.AuthorizeURL, c.TokenURL)
	}
	if len(c.Scopes) != 1 || c.Scopes[0] != "account" {
		t.Errorf("scopes = %q, want only account", c.Scopes)
	}
	if c.ClientAuth != oauthclient.AuthBasic {
		t.Error("Bitbucket Cloud's token address takes the consumer's key and secret as HTTP Basic: ClientAuth must be AuthBasic")
	}
	if !c.RotatesRefresh {
		t.Error("Bitbucket Cloud replaces refresh tokens: RotatesRefresh must be set")
	}
	if c.Client != a.client {
		t.Error("the sign-in doesn't use the adapter's own client")
	}
	if c.ClientID != "key1" || c.RedirectURL != app.RedirectURL {
		t.Errorf("app = %q, %q", c.ClientID, c.RedirectURL)
	}
	u, err := c.AuthURL(oauthclient.NewState(), oauthclient.NewVerifier())
	if err != nil {
		t.Fatal(err)
	}
	p, _ := url.Parse(u)
	if got := p.Query().Get("scope"); got != "account" {
		t.Errorf("the sign-in page asks for scope %q, want account", got)
	}

	// A configured web address is used, and each config has its own scopes.
	b := New(Config{Web: "https://bb.example/"})
	c2 := b.SignIn(app)
	if c2.AuthorizeURL != "https://bb.example/site/oauth2/authorize" {
		t.Errorf("configured address: %q", c2.AuthorizeURL)
	}
	c2.Scopes[0] = "repository:write"
	if got := b.SignIn(app).Scopes; got[0] != "account" {
		t.Errorf("a caller's change reached the next config: %q", got)
	}
}

func TestSignInAgainstFake(t *testing.T) {
	t.Parallel()
	f := &signInFake{user: userAnswer(`{"type":"user","uuid":"{aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa}","nickname":"alice","username":"alice-old","display_name":"Alice Doe","account_id":"557058:x"}`)}
	a, logs := signInSetup(t, f)
	c := a.SignIn(SignInApp{ClientID: "key1", RedirectURL: "http://127.0.0.1/cb",
		ClientSecret: func(context.Context) (string, error) { return secretTok, nil }})
	ctx := context.Background()
	tok, err := c.Exchange(ctx, "code-1", verifier)
	if err != nil {
		t.Fatal(err)
	}
	if tok.Access != accessTok {
		t.Fatalf("exchange got %v", tok)
	}
	if got := f.forms[0]; got.Get("grant_type") != "authorization_code" || got.Get("code_verifier") != verifier {
		t.Errorf("exchange sent %v", got)
	}

	id, err := a.Identity(ctx, tok.Access)
	if err != nil {
		t.Fatal(err)
	}
	want := oauthclient.Identity{ID: alice, Login: "alice", Name: "Alice Doe"}
	if id != want {
		t.Errorf("Identity = %+v, want %+v", id, want)
	}
	if f.auth[0] != "Bearer "+accessTok {
		t.Errorf("/2.0/user was asked with %q, want the sign-in's token", f.auth[0])
	}
	noSignInSecret(t, logs, nil)

	// A refresh answered with the same refresh token can't be used again.
	_, err = c.Refresh(ctx, tok.Refresh)
	if !errors.Is(err, oauthclient.ErrSignInAgain) {
		t.Errorf("a refresh without a new refresh token: %v, want ErrSignInAgain", err)
	}
	noSignInSecret(t, logs, err)
	f.mu.Lock()
	f.rotate = true
	f.mu.Unlock()
	if _, err := c.Refresh(ctx, "older-refresh"); err != nil {
		t.Errorf("a rotated refresh: %v", err)
	}
}

// The fake refuses the body style, so a sign-in that sent the consumer's
// secret in the body fails, without the secret in the error or the log.
func TestSignInFakeRefusesBodyStyle(t *testing.T) {
	t.Parallel()
	f := &signInFake{user: userAnswer(`{}`)}
	a, logs := signInSetup(t, f)
	c := a.SignIn(SignInApp{ClientID: "key1", RedirectURL: "http://127.0.0.1/cb",
		ClientSecret: func(context.Context) (string, error) { return secretTok, nil }})
	c.ClientAuth = oauthclient.AuthInBody
	_, err := c.Exchange(context.Background(), "code-1", verifier)
	if err == nil {
		t.Fatal("the body style was accepted")
	}
	noSignInSecret(t, logs, err)
	if got := f.forms[0]; got.Get("client_secret") != secretTok {
		t.Errorf("the body style sent %v", got)
	}
}

func TestIdentityLoginAndName(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ body, login, name string }{
		{`{"type":"user","uuid":"` + alice + `","username":"alice-u","display_name":"Alice"}`, "alice-u", "Alice"},
		{`{"type":"user","uuid":"` + alice + `","nickname":"al\u0007ice","username":"alice-u","display_name":"A‮B"}`, "alice-u", ""},
		{`{"type":"user","uuid":"` + alice + `","nickname":"  alice  ","display_name":"` + strings.Repeat("x", 101) + `"}`, "alice", ""},
		{`{"type":"user","uuid":"` + alice + `"}`, "", ""},
	} {
		a, _ := signInSetup(t, &signInFake{user: userAnswer(tc.body)})
		id, err := a.Identity(context.Background(), accessTok)
		if err != nil {
			t.Errorf("%s: %v", tc.body, err)
			continue
		}
		if id.ID != alice || id.Login != tc.login || id.Name != tc.name {
			t.Errorf("%s: %+v, want login %q name %q", tc.body, id, tc.login, tc.name)
		}
	}
}

func TestIdentityFailsClosed(t *testing.T) {
	t.Parallel()
	status := func(st int) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(st)
			fmt.Fprintf(w, `{"error":{"message":"no %s"}}`, r.Header.Get("Authorization"))
		}
	}
	for name, tc := range map[string]struct {
		user  func(http.ResponseWriter, *http.Request)
		again bool
	}{
		"refused":     {status(http.StatusUnauthorized), true},
		"forbidden":   {status(http.StatusForbidden), true},
		"down":        {status(http.StatusInternalServerError), false},
		"not JSON":    {userAnswer(`<html>` + accessTok), false},
		"empty":       {userAnswer(``), false},
		"a team":      {userAnswer(`{"type":"team","uuid":"` + alice + `"}`), false},
		"no type":     {userAnswer(`{"uuid":"` + alice + `"}`), false},
		"no uuid":     {userAnswer(`{"type":"user","nickname":"alice"}`), false},
		"bad uuid":    {userAnswer(`{"type":"user","uuid":"alice"}`), false},
		"braces only": {userAnswer(`{"type":"user","uuid":"{}"}`), false},
	} {
		a, logs := signInSetup(t, &signInFake{user: tc.user})
		id, err := a.Identity(context.Background(), accessTok)
		if err == nil || id != (oauthclient.Identity{}) {
			t.Errorf("%s: %+v, %v; want an error and no identity", name, id, err)
			continue
		}
		if got := errors.Is(err, oauthclient.ErrSignInAgain); got != tc.again {
			t.Errorf("%s: sign in again = %v, want %v (%v)", name, got, tc.again, err)
		}
		noSignInSecret(t, logs, err)
	}

	// No token: no call at all.
	f := &signInFake{user: userAnswer(`{"type":"user","uuid":"` + alice + `"}`)}
	a, _ := signInSetup(t, f)
	if _, err := a.Identity(context.Background(), ""); !errors.Is(err, oauthclient.ErrSignInAgain) {
		t.Errorf("no token: %v", err)
	}
	if len(f.auth) != 0 {
		t.Errorf("no token still asked Bitbucket %d times", len(f.auth))
	}
}
