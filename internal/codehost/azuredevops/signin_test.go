package azuredevops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mergepace/mergepace/internal/integration/oauthclient"
)

// Each signed-in person's token names how the fake profile answers.
const (
	tokGood      = "ado-signin-good-9d1e"
	tokRefused   = "ado-signin-refused-9d1e"   // 401
	tokForbidden = "ado-signin-forbidden-9d1e" // 403
	tokPage      = "ado-signin-page-9d1e"      // the sign-in page (203)
	tokNoID      = "ado-signin-noid-9d1e"
	tokBadID     = "ado-signin-badid-9d1e"
	tokNoEmail   = "ado-signin-noemail-9d1e"
	tokBadEmail  = "ado-signin-bademail-9d1e"
	tokBroken    = "ado-signin-broken-9d1e" // 500 that echoes the token
	tokNotJSON   = "ado-signin-notjson-9d1e"
	tokOddName   = "ado-signin-oddname-9d1e"
	profileID    = "66666666-AAAA-4BBB-8CCC-DDDDDDDDDDDD"
)

// fakeProfile is Azure DevOps's profile API at /_apis/profile/profiles/me:
// it answers by the bearer token sent, and wants api-version 7.0.
func fakeProfile(t *testing.T) *httptest.Server {
	t.Helper()
	write := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	profile := func(id, email, name string) map[string]any {
		return map[string]any{"id": id, "emailAddress": email, "displayName": name, "publicAlias": id, "coreRevision": 5}
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/_apis/profile/profiles/me" || r.Method != http.MethodGet || r.URL.Query().Get("api-version") != "7.0" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch tok {
		case tokGood:
			write(w, profile(profileID, "Dev@Acme.example", "  Dev Person "))
		case tokRefused:
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"bad token ` + tok + `"}`))
		case tokForbidden:
			w.WriteHeader(http.StatusForbidden)
		case tokPage:
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusNonAuthoritativeInfo)
			_, _ = w.Write([]byte("<html>Sign in " + tok + "</html>"))
		case tokNoID:
			write(w, profile("", "dev@acme.example", "Dev"))
		case tokBadID:
			write(w, profile("not-a-guid", "dev@acme.example", "Dev"))
		case tokNoEmail:
			write(w, profile(profileID, "", "Dev"))
		case tokBadEmail:
			write(w, profile(profileID, "dev@acme.example,admin@acme.example", "Dev"))
		case tokBroken:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"boom ` + tok + `"}`))
		case tokNotJSON:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("{" + tok))
		case tokOddName:
			write(w, profile(profileID, "dev@acme.example", "Dev\x1b[31m"))
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestSignInAddressesAndScope(t *testing.T) {
	t.Parallel()
	srv, _ := fakeAzureDevOps(t)
	a := newAdapter(t, srv)
	secret := func(context.Context) (string, error) { return "s3cret", nil }
	for tenant, want := range map[string]string{
		"":                                     "https://login.microsoftonline.com/common/oauth2/v2.0/",
		"organizations":                        "https://login.microsoftonline.com/organizations/oauth2/v2.0/",
		"acme.onmicrosoft.com":                 "https://login.microsoftonline.com/acme.onmicrosoft.com/oauth2/v2.0/",
		"77777777-7777-7777-7777-777777777777": "https://login.microsoftonline.com/77777777-7777-7777-7777-777777777777/oauth2/v2.0/",
	} {
		c, err := a.SignIn(SignInConfig{Tenant: tenant, ClientID: "app-1", ClientSecret: secret, RedirectURL: "https://mp.example/signin/back"})
		if err != nil {
			t.Fatalf("SignIn(%q): %v", tenant, err)
		}
		if c.AuthorizeURL != want+"authorize" || c.TokenURL != want+"token" {
			t.Errorf("SignIn(%q) addresses = %q, %q; want under %q", tenant, c.AuthorizeURL, c.TokenURL, want)
		}
		if !slices.Equal(c.Scopes, []string{"499b84ac-1321-427f-aa17-267ca6975798/vso.profile", "offline_access"}) {
			t.Errorf("SignIn(%q) scopes = %q; want only reading the profile, and a refresh token", tenant, c.Scopes)
		}
		if !c.RotatesRefresh || c.Client != a.http || c.ClientID != "app-1" || c.ClientSecret == nil || c.RedirectURL != "https://mp.example/signin/back" {
			t.Errorf("SignIn(%q) = %+v; want rotating refresh tokens on the adapter's own client, with the app's settings", tenant, c)
		}
		auth, err := c.AuthURL(oauthclient.NewState(), oauthclient.NewVerifier())
		if err != nil {
			t.Fatal(err)
		}
		u, _ := url.Parse(auth)
		if got := u.Query().Get("scope"); got != "499b84ac-1321-427f-aa17-267ca6975798/vso.profile offline_access" {
			t.Errorf("SignIn(%q) asks for scope %q", tenant, got)
		}
	}
	// The scopes are a copy: changing one config's never changes the next.
	c, _ := a.SignIn(SignInConfig{})
	c.Scopes[0] = "499b84ac-1321-427f-aa17-267ca6975798/vso.code_full"
	if c2, _ := a.SignIn(SignInConfig{}); c2.Scopes[0] != "499b84ac-1321-427f-aa17-267ca6975798/vso.profile" {
		t.Errorf("a changed config changed the sign-in scope to %q", c2.Scopes[0])
	}
}

func TestSignInRefusesATenantThatIsntOne(t *testing.T) {
	t.Parallel()
	srv, _ := fakeAzureDevOps(t)
	a := newAdapter(t, srv)
	for _, tenant := range []string{
		"evil.example/x", "../common", "common?x=1", "common#x", "a b", "-acme", "acme-", "acme..example",
		"evil.example@other", "common\n", strings.Repeat("a", 254),
	} {
		if c, err := a.SignIn(SignInConfig{Tenant: tenant, ClientID: "app-1"}); !errors.Is(err, errTenant) || c.AuthorizeURL != "" || c.TokenURL != "" {
			t.Errorf("SignIn(%q) = %q, %v; want refused", tenant, c.AuthorizeURL, err)
		}
	}
}

// TestSignInTokenCallsOnTheAdaptersClient exchanges a code and refreshes
// through the config SignIn made, against a fake token address: the calls
// go out on the adapter's client, and a refresh without a new refresh
// token means signing in again (Entra ID replaces it on every use).
func TestSignInTokenCallsOnTheAdaptersClient(t *testing.T) {
	t.Parallel()
	var refreshes atomic.Int32
	tokens := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/acme.onmicrosoft.com/oauth2/v2.0/token" || r.ParseForm() != nil || r.PostForm.Get("client_id") != "app-1" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.PostForm.Get("grant_type") {
		case "authorization_code":
			_, _ = w.Write([]byte(`{"access_token":"` + tokGood + `","token_type":"Bearer","refresh_token":"r1","expires_in":3600}`))
		case "refresh_token":
			refreshes.Add(1)
			_, _ = w.Write([]byte(`{"access_token":"a2","token_type":"Bearer","expires_in":3600}`))
		}
	}))
	t.Cleanup(tokens.Close)
	// The fake shares one certificate with every httptest TLS server, so
	// the adapter's TLS settings take it.
	a := newAdapter(t, tokens)
	c, err := a.SignIn(SignInConfig{Tenant: "acme.onmicrosoft.com", ClientID: "app-1", RedirectURL: "https://mp.example/back"})
	if err != nil {
		t.Fatal(err)
	}
	c.TokenURL = strings.Replace(c.TokenURL, "https://login.microsoftonline.com", tokens.URL, 1)
	ctx := context.Background()
	tok, err := c.Exchange(ctx, "code-1", oauthclient.NewVerifier())
	if err != nil || tok.Access != tokGood || tok.Refresh != "r1" {
		t.Fatalf("Exchange = %v, %v; want the fake's tokens", tok.Access == tokGood, err)
	}
	if _, err := c.Refresh(ctx, tok.Refresh); !errors.Is(err, oauthclient.ErrSignInAgain) || refreshes.Load() != 1 {
		t.Errorf("Refresh without a new refresh token = %v after %d calls; want sign in again", err, refreshes.Load())
	}
}

func TestIdentityReadsTheProfile(t *testing.T) {
	t.Parallel()
	srv := fakeProfile(t)
	a := newAdapter(t, srv)
	id, err := a.identityAt(context.Background(), srv.URL+"/_apis/profile/profiles/me", tokGood)
	want := oauthclient.Identity{ID: strings.ToLower(profileID), Login: "Dev@Acme.example", Name: "Dev Person"}
	if err != nil || id != want {
		t.Fatalf("Identity = %+v, %v; want %+v", id, err, want)
	}
	// A display name with control characters isn't shown.
	id, err = a.identityAt(context.Background(), srv.URL+"/_apis/profile/profiles/me", tokOddName)
	if err != nil || id.Name != "" || id.ID != strings.ToLower(profileID) {
		t.Errorf("Identity with an odd name = %+v, %v; want no name", id, err)
	}
	if profileURL != "https://app.vssps.visualstudio.com/_apis/profile/profiles/me" {
		t.Errorf("Identity reads %q; want the signed-in person's own profile", profileURL)
	}
}

func TestIdentityFailsClosedWithoutTheToken(t *testing.T) {
	t.Parallel()
	srv := fakeProfile(t)
	a := newAdapter(t, srv)
	u := srv.URL + "/_apis/profile/profiles/me"
	for tok, again := range map[string]bool{
		"":                      true,
		"two words":             true,
		"line\nbreak":           true,
		tokRefused:              true,
		tokForbidden:            true,
		tokPage:                 true,
		"ado-signin-unknown-1f": true,
		tokNoID:                 false,
		tokBadID:                false,
		tokNoEmail:              false,
		tokBadEmail:             false,
		tokBroken:               false,
		tokNotJSON:              false,
	} {
		id, err := a.identityAt(context.Background(), u, tok)
		if err == nil || id != (oauthclient.Identity{}) {
			t.Errorf("Identity(%q) = %+v, %v; want an error and no account", tok, id, err)
			continue
		}
		if got := errors.Is(err, oauthclient.ErrSignInAgain); got != again {
			t.Errorf("Identity(%q) error %q: sign in again = %v, want %v", tok, err, got, again)
		}
		if tok != "" {
			for _, s := range []string{err.Error(), fmt.Sprintf("%+v", err), fmt.Sprintf("%#v", err)} {
				if strings.Contains(s, tok) || strings.Contains(s, "9d1e") {
					t.Errorf("Identity(%q) error holds the token: %s", tok, s)
				}
			}
		}
	}
	// A canceled call is an error too, without the token.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.identityAt(ctx, u, tokGood); err == nil || strings.Contains(err.Error(), tokGood) {
		t.Errorf("Identity on a canceled call = %v; want an error without the token", err)
	}
}
