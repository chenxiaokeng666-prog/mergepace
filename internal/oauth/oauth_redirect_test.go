package oauth

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/mergepace/mergepace/internal/agenttoken"
)

func TestRedirectRules(t *testing.T) {
	for raw, want := range map[string]bool{
		"https://claude.ai/api/mcp/auth_callback": true,
		"http://localhost:3118/callback":          true,
		"http://127.0.0.1/callback":               true,
		"http://evil.example/cb":                  false,
		"https://x.example/cb#frag":               false,
		"https://user:pw@x.example/cb":            false,
		"javascript:alert(1)":                     false,
		"ftp://x.example/":                        false,
		"http://[::1]:3118/callback":              true,
		"http://LOCALHOST:3118/callback":          false, // #1871: refused today, so stays refused
	} {
		if got := allowedRedirect(raw); got != want {
			t.Errorf("allowedRedirect(%q) = %v, want %v", raw, got, want)
		}
	}
	for _, c := range []struct {
		reg, req string
		want     bool
	}{
		{"http://localhost/callback", "http://localhost:51234/callback", true},
		{"http://127.0.0.1/callback", "http://127.0.0.1:9/callback", true},
		{"http://localhost/callback", "http://127.0.0.1:9/callback", false},
		{"http://localhost/callback", "http://localhost:9/other", false},
		{"https://claude.ai/api/mcp/auth_callback", "https://claude.ai/api/mcp/auth_callback", true},
		{"https://claude.ai/api/mcp/auth_callback", "https://claude.ai:8443/api/mcp/auth_callback", false},
	} {
		if got := redirectMatches(c.reg, c.req); got != c.want {
			t.Errorf("redirectMatches(%q, %q) = %v", c.reg, c.req, got)
		}
	}
}

func TestSealedKindsDontMix(t *testing.T) {
	s := New("https://m.example", []byte("0123456789abcdef0123456789abcdef"))
	tok, _ := s.seal(sealed{Kind: "refresh", ID: "x", Exp: time.Now().Add(time.Hour).Unix(), User: &User{Login: "octo"}})
	if _, err := s.Verify(tok); err == nil {
		t.Fatal("a refresh token passed as an access token")
	}
	acc, _ := s.seal(sealed{Kind: "access", ID: "y", Exp: time.Now().Add(-time.Second).Unix(), User: &User{Login: "octo"}})
	if _, err := s.Verify(acc); err == nil {
		t.Fatal("an expired access token passed")
	}
	other := New("https://m.example", []byte("another key that is long enough!"))
	gid, _ := s.newGrant(context.Background(), 0, time.Now(), time.Now().Add(GrantTTL))
	good, _ := s.seal(sealed{Kind: "access", ID: "z", Exp: time.Now().Add(time.Hour).Unix(), User: &User{Login: "octo"}, Grant: gid})
	if _, err := other.Verify(good); err == nil {
		t.Fatal("a token from another key passed")
	}
	if u, err := s.Verify(good); err != nil || u.Login != "octo" {
		t.Fatalf("good token: %v %v", u, err)
	}
}

func TestPKCE(t *testing.T) {
	// RFC 7636 appendix B.
	if !pkceOK("E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM", "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk") {
		t.Fatal("RFC example failed")
	}
	if pkceOK("E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM", "short") {
		t.Fatal("short verifier accepted")
	}
}

func TestKeyComesFromTheDecodedTokenKey(t *testing.T) {
	const hexKey = "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"
	root, err := agenttoken.ParseKey(hexKey)
	if err != nil {
		t.Fatal(err)
	}
	if len(root) != 32 {
		t.Fatalf("hex key gave %d bytes, want the 32 decoded ones", len(root))
	}
	s := New("https://m.example", root)
	if !bytes.Equal(s.key, agenttoken.DeriveKey(root, "mergepace oauth v1")) {
		t.Fatal("the connector key isn't derived like access keys")
	}
	if bytes.Equal(s.key, agenttoken.DeriveKey(root, "mergepace agent tokens v1")) {
		t.Fatal("the connector and access keys share one key")
	}
	// The hex text itself is a different secret.
	if bytes.Equal(New("https://m.example", []byte(hexKey)).key, s.key) {
		t.Fatal("the hex text and its decoded bytes gave the same key")
	}
}

// TestLongestLinkFitsWhenLittleIsEscaped checks that, at the registration
// limits, a sign-in link fits MaxLink when its redirect URI needs little
// escaping. Escaping can make a link longer (see
// TestOverlongLinkGetsExplanation); those clients get the explanatory page.
func TestLongestLinkFitsWhenLittleIsEscaped(t *testing.T) {
	s := New("https://mergepace-dev.fly.dev", []byte("0123456789abcdef0123456789abcdef"))
	uri := "https://x.example/" + strings.Repeat("/", maxRedirectChars-len("https://x.example/"))
	id, _ := s.seal(sealed{Kind: "client", ID: randomID(), Name: strings.Repeat("n", maxNameChars), URIs: []string{uri}, Created: time.Now().Unix()})
	q := url.Values{"response_type": {"code"}, "client_id": {id}, "redirect_uri": {uri}, "state": {strings.Repeat("s", maxStateChars)},
		"code_challenge": {strings.Repeat("c", 128)}, "code_challenge_method": {"S256"}, "scope": {Scope}, "resource": {s.Resource()}}
	if n := len("/oauth/authorize?" + q.Encode()); n > MaxLink {
		t.Fatalf("worst-case link is %d characters, over %d", n, MaxLink)
	}
}

func TestOverlongLinkGetsExplanation(t *testing.T) {
	s := New("https://m.example", []byte("0123456789abcdef0123456789abcdef"))
	s.Check = func(*http.Request) (*User, Refusal) { return nil, RefusalEnded }
	s.LoginURL = func(next string) string { return "/login?next=" + url.QueryEscape(next) }
	// Within the 300-character limit, but every "<" grows when escaped.
	base := "https://x.example/cb?a="
	uri := base + strings.Repeat("<", maxRedirectChars-len(base))
	if !allowedRedirect(uri) {
		t.Fatal("test redirect URI isn't allowed")
	}
	id, _ := s.seal(sealed{Kind: "client", ID: randomID(), URIs: []string{uri}, Created: time.Now().Unix()})
	q := url.Values{"response_type": {"code"}, "client_id": {id}, "redirect_uri": {uri},
		"code_challenge": {strings.Repeat("c", 43)}, "code_challenge_method": {"S256"}}
	target := "/oauth/authorize?" + q.Encode()
	if len(target) <= MaxLink {
		t.Fatalf("test link is only %d characters", len(target))
	}
	w := httptest.NewRecorder()
	s.authorize(w, httptest.NewRequest("GET", target, nil))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "Sign in to Mergepace first") {
		t.Fatalf("got %d %q, want the explanatory page", w.Code, w.Body.String())
	}
}

// A registered name over maxNameChars is cut by letters, not bytes, so a
// multi-byte name never ends in a broken character.
func TestRegisterCutsLongNameByLetters(t *testing.T) {
	t.Parallel()
	s := New("https://m.example", []byte("0123456789abcdef0123456789abcdef"))
	body := `{"client_name":"` + strings.Repeat("é", maxNameChars+10) + `","redirect_uris":["https://app.example/cb"],"token_endpoint_auth_method":"none"}`
	w := httptest.NewRecorder()
	s.register(w, httptest.NewRequest(http.MethodPost, "/oauth/register", strings.NewReader(body)))
	if w.Code != http.StatusCreated {
		t.Fatalf("register: %d %s", w.Code, w.Body)
	}
	var out struct {
		Name string `json:"client_name"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !utf8.ValidString(out.Name) || utf8.RuneCountInString(out.Name) != maxNameChars {
		t.Fatalf("name is %d letters (valid UTF-8: %v), want %d", utf8.RuneCountInString(out.Name), utf8.ValidString(out.Name), maxNameChars)
	}
}
