// Package oauthclient is the OAuth 2 sign-in every code host or tracker
// adapter uses, built once on the integrations base: the authorization-code
// flow with PKCE (S256), the code exchange, and refreshing, including for a
// service that replaces the refresh token on every use. Calls go through the
// adapter's own integration.Client, with a 10-second limit on each token
// call. Storing and sealing tokens, and the lock that keeps a rotating
// refresh to one at a time, belong to the caller (docs/design/hosts,
// "Connecting a host"); nothing here logs, and no error holds a token, a
// code, a verifier or a secret.
package oauthclient

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mergepace/mergepace/internal/integration"
)

// TokenTimeout bounds each token call (an exchange or a refresh): the
// limit on the call a caller makes under its refresh lock.
const TokenTimeout = 10 * time.Second

// ErrSignInAgain is wrapped by the errors that mean the sign-in can't be
// used any more and the person must sign in (or connect) again: the
// service refused the code or the refresh token, or a service that
// replaces refresh tokens answered a refresh without a new one.
var ErrSignInAgain = errors.New("sign in again")

// Config is one OAuth app on one service.
type Config struct {
	// AuthorizeURL is the service's page the person signs in on, and
	// TokenURL its token address; both https://.
	AuthorizeURL string
	TokenURL     string
	// ClientID is the app's ID.
	ClientID string
	// ClientSecret answers the app's secret, read only for the call that
	// sends it, so it is never kept in the Config as text. Nil for an app
	// with no secret (PKCE alone).
	ClientSecret func(ctx context.Context) (string, error)
	// Scopes are what the sign-in asks for, sent space-separated.
	Scopes []string
	// RedirectURL is Mergepace's own address the service sends the person
	// back to: https://, or http:// on a loopback host.
	RedirectURL string
	// ClientAuth is how the token calls send the client ID and secret:
	// in the form body (the default) or as HTTP Basic, for a service
	// whose token address asks for that.
	ClientAuth ClientAuth
	// RotatesRefresh says the service replaces the refresh token on every
	// use: a refresh answered without a new one is an error.
	RotatesRefresh bool
	// Client makes the token calls: the adapter's own integration.Client.
	Client *integration.Client

	// called, when set (tests only), sees the context of each token call.
	called func(ctx context.Context)
}

// ClientAuth is how a token call sends the app's client ID and secret
// (RFC 6749 section 2.3.1).
type ClientAuth int

const (
	// AuthInBody sends client_id and client_secret in the form body: the
	// default.
	AuthInBody ClientAuth = iota
	// AuthBasic sends them as an Authorization: Basic header, each
	// form-encoded first, and neither in the body. An app with no secret
	// (PKCE alone) has nothing to send as Basic, so its client_id goes in
	// the body as a public client's does.
	AuthBasic
)

// Token is what the service answered. Its String, GoString and LogValue
// never show the tokens.
type Token struct {
	Access  string
	Refresh string
	// IDToken is the signed ID token an OpenID Connect service sends with
	// the access token ("" when it sent none). It isn't checked here: an
	// identity adapter checks it (internal/integration/idtoken) before
	// trusting anything in it.
	IDToken string
	// Expiry is when Access ends; zero when the service didn't say.
	Expiry time.Time
}

const hidden = "oauthclient.Token{hidden}"

func (Token) String() string               { return hidden }
func (Token) GoString() string             { return hidden }
func (Token) LogValue() slog.Value         { return slog.StringValue(hidden) }
func (t Token) Format(f fmt.State, _ rune) { fmt.Fprint(f, hidden) }

// Identity is who signed in, as an adapter reads it from the service's own
// "who am I" call.
type Identity struct {
	// ID is the service's stable ID for the account: the one to key on, as
	// a login can be renamed.
	ID string
	// Login is the account's handle, and Name its display name ("" when
	// none).
	Login string
	Name  string
}

// Check refuses an Identity without the stable ID to key on.
func (i Identity) Check() error {
	if strings.TrimSpace(i.ID) == "" {
		return &Error{msg: "The service didn't say which account signed in; sign in again."}
	}
	return nil
}

// Error is a sign-in step that failed, in plain words that say what to do.
// It never holds a token, a code, a verifier, a secret or the service's own
// text.
type Error struct {
	// Code is the service's OAuth error code when it is one of the
	// standard ones (invalid_grant, invalid_client …); "" otherwise.
	Code string
	msg  string
	err  error
}

func (e *Error) Error() string { return e.msg }

// Unwrap is the cause: ErrSignInAgain, an *integration.Error, or nil.
func (e *Error) Unwrap() error { return e.err }

// NewVerifier is a new PKCE code verifier: 32 random bytes, 43 characters.
// Keep it with the sign-in's state until the person comes back.
func NewVerifier() string { return random() }

// NewState is a new state value to match the person's return to their
// sign-in: 32 random bytes, 43 characters.
func NewState() string { return random() }

// NewNonce is a new nonce for an OpenID Connect sign-in (AuthURLNonce): 32
// random bytes, 43 characters. The service puts it in the ID token, so a
// token from another sign-in is refused. Keep it with the sign-in's state.
func NewNonce() string { return random() }

func random() string {
	b := make([]byte, 32)
	rand.Read(b) // never fails (crypto/rand)
	return base64.RawURLEncoding.EncodeToString(b)
}

// validVerifier is RFC 7636's code verifier: 43 to 128 unreserved
// characters.
func validVerifier(v string) bool {
	if len(v) < 43 || len(v) > 128 {
		return false
	}
	for _, r := range v {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '.', r == '_', r == '~':
		default:
			return false
		}
	}
	return true
}

// validNonce is a nonce AuthURLNonce sends: 16 to 512 letters, digits,
// "-" or "_" (NewNonce makes 43).
func validNonce(n string) bool {
	if len(n) < 16 || len(n) > 512 {
		return false
	}
	for _, r := range n {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}

func challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// bug is a mistake in how Mergepace calls this package, not anything a
// person did.
func bug(what string) error {
	return &Error{msg: "Mergepace couldn't start the sign-in (" + what + "); this is a bug in Mergepace."}
}

// httpsURL parses an https:// address with a host and no fragment.
func httpsURL(raw string) (*url.URL, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
		return nil, false
	}
	return u, true
}

func (c Config) checkRedirect() error {
	u, err := url.Parse(c.RedirectURL)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
		return &Error{msg: "The sign-in's return address isn't a full address; set the server's public address (https://…)."}
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		h := u.Hostname()
		if ip := net.ParseIP(h); h == "localhost" || (ip != nil && ip.IsLoopback()) {
			return nil
		}
	}
	return &Error{msg: "The sign-in's return address must start with https:// (http:// only on this computer); set the server's public address."}
}

func (c Config) check() error {
	if strings.TrimSpace(c.ClientID) == "" {
		return &Error{msg: "The sign-in app has no client ID; set it in the server's file."}
	}
	return c.checkRedirect()
}

// AuthURL is the address to send the person to: the service's sign-in page
// with the app's ID, the return address, the scopes, state and the PKCE
// S256 challenge of verifier (from NewVerifier).
func (c Config) AuthURL(state, verifier string) (string, error) {
	return c.AuthURLNonce(state, verifier, "")
}

// AuthURLNonce is AuthURL with a nonce (from NewNonce) for an OpenID
// Connect sign-in, sent as the nonce parameter; "" sends none, as AuthURL
// does.
func (c Config) AuthURLNonce(state, verifier, nonce string) (string, error) {
	u, ok := httpsURL(c.AuthorizeURL)
	if !ok {
		return "", &Error{msg: "The sign-in page's address must be a full https:// address; check it in the server's file."}
	}
	if err := c.check(); err != nil {
		return "", err
	}
	if len(state) < 16 || len(state) > 512 {
		return "", bug("a state of 16 to 512 characters is needed: use NewState")
	}
	if !validVerifier(verifier) {
		return "", bug("the verifier isn't a PKCE verifier: use NewVerifier")
	}
	if nonce != "" && !validNonce(nonce) {
		return "", bug("a nonce of 16 to 512 letters, digits, - or _ is needed: use NewNonce")
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", c.ClientID)
	q.Set("redirect_uri", c.RedirectURL)
	if len(c.Scopes) > 0 {
		q.Set("scope", strings.Join(c.Scopes, " "))
	} else {
		q.Del("scope")
	}
	q.Set("state", state)
	q.Set("code_challenge", challenge(verifier))
	q.Set("code_challenge_method", "S256")
	if nonce != "" {
		q.Set("nonce", nonce)
	} else {
		q.Del("nonce")
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// Exchange trades the code the person came back with for a Token, sending
// the verifier the sign-in started with.
func (c Config) Exchange(ctx context.Context, code, verifier string) (Token, error) {
	if code == "" {
		return Token{}, &Error{msg: "The service sent no sign-in code back; sign in again.", err: ErrSignInAgain}
	}
	if !validVerifier(verifier) {
		return Token{}, bug("the verifier isn't a PKCE verifier: use NewVerifier")
	}
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", c.RedirectURL)
	form.Set("code_verifier", verifier)
	return c.token(ctx, form, "")
}

// Refresh trades a refresh token for a new Token. For a service that
// rotates refresh tokens, an answer without a new refresh token is an
// error wrapping ErrSignInAgain: the old one must not be used again. For
// one that doesn't, the Token keeps refreshToken when the answer has none.
func (c Config) Refresh(ctx context.Context, refreshToken string) (Token, error) {
	if refreshToken == "" {
		return Token{}, &Error{msg: "There is no saved sign-in to renew; sign in again.", err: ErrSignInAgain}
	}
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", refreshToken)
	form.Set("redirect_uri", c.RedirectURL)
	return c.token(ctx, form, refreshToken)
}

// answer is a token endpoint's answer (RFC 6749 sections 5.1 and 5.2).
type answer struct {
	AccessToken  string          `json:"access_token"`
	TokenType    string          `json:"token_type"`
	RefreshToken string          `json:"refresh_token"`
	IDToken      string          `json:"id_token"`
	ExpiresIn    json.RawMessage `json:"expires_in"`
	Error        string          `json:"error"`
}

// token makes one token call; old is the refresh token being used ("" for
// an exchange).
func (c Config) token(ctx context.Context, form url.Values, old string) (Token, error) {
	if c.Client == nil {
		return Token{}, bug("no client")
	}
	if _, ok := httpsURL(c.TokenURL); !ok {
		return Token{}, &Error{msg: "The sign-in's token address must be a full https:// address; check it in the server's file."}
	}
	if err := c.check(); err != nil {
		return Token{}, err
	}
	header := http.Header{"Content-Type": {"application/x-www-form-urlencoded"}}
	switch c.ClientAuth {
	case AuthInBody, AuthBasic:
	default:
		return Token{}, bug("an unknown way of sending the app's credentials")
	}
	var secret string
	if c.ClientSecret != nil {
		s, err := c.ClientSecret(ctx)
		if err != nil || s == "" {
			// The cause isn't kept: it could say more than it should.
			return Token{}, &Error{msg: "Mergepace couldn't read the sign-in app's secret; check that it is set in the server's environment."}
		}
		secret = s
	}
	if c.ClientAuth == AuthBasic && secret != "" {
		// RFC 6749 section 2.3.1: each part form-encoded, then Basic.
		pair := url.QueryEscape(c.ClientID) + ":" + url.QueryEscape(secret)
		header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(pair)))
	} else {
		form.Set("client_id", c.ClientID)
		if secret != "" {
			form.Set("client_secret", secret)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, TokenTimeout)
	defer cancel()
	if c.called != nil {
		c.called(ctx)
	}
	var a answer
	// A POST that isn't Idempotent: sent once, never again (a code or a
	// rotating refresh token works only once).
	resp, err := c.Client.JSON(ctx, integration.Request{
		Method: http.MethodPost,
		URL:    c.TokenURL,
		Header: header,
		Body:   []byte(form.Encode()),
	}, nil, &a)
	title := c.Client.Title
	if title == "" {
		title = "The service"
	}
	if err != nil {
		if resp != nil && (resp.Status == http.StatusBadRequest || resp.Status == http.StatusUnauthorized) {
			var e answer
			if json.Unmarshal(resp.Body, &e) == nil && e.Error != "" {
				return Token{}, refused(title, e.Error)
			}
		}
		return Token{}, &Error{msg: err.Error(), err: err}
	}
	if a.Error != "" {
		return Token{}, refused(title, a.Error)
	}
	if a.AccessToken == "" || !strings.EqualFold(a.TokenType, "bearer") {
		return Token{}, &Error{msg: title + " answered the sign-in without a token Mergepace can use; try again, or sign in again."}
	}
	t := Token{Access: a.AccessToken, Refresh: a.RefreshToken, IDToken: a.IDToken}
	if secs, ok := expiresIn(a.ExpiresIn); ok {
		now := time.Now
		if c.Client.Now != nil {
			now = c.Client.Now
		}
		t.Expiry = now().Add(time.Duration(secs) * time.Second)
	}
	if old != "" {
		switch {
		case c.RotatesRefresh && (t.Refresh == "" || t.Refresh == old):
			return Token{}, &Error{msg: title + " renewed the sign-in without a new refresh token, so it can't be renewed again; sign in again.", err: ErrSignInAgain}
		case t.Refresh == "":
			t.Refresh = old
		}
	}
	return t, nil
}

// expiresIn reads expires_in as a number or a quoted number of seconds;
// ok false when it is missing, not positive or more than ten years.
func expiresIn(raw json.RawMessage) (int64, bool) {
	s := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 || n > 10*365*24*3600 {
		return 0, false
	}
	return n, true
}

// refused says a standard OAuth error code in plain words. The service's
// own description is never used: it is outside text and could hold
// anything.
func refused(title, code string) error {
	e := &Error{}
	switch code {
	case "invalid_grant":
		e.Code, e.err = code, ErrSignInAgain
		e.msg = title + " refused the sign-in: it has ended or was already used. Sign in again."
	case "invalid_client", "unauthorized_client":
		e.Code = code
		e.msg = title + " refused Mergepace's sign-in app: check its client ID and secret in the server's settings."
	case "invalid_scope":
		e.Code = code
		e.msg = title + " refused the access Mergepace asks for: check the scopes the sign-in app may ask for."
	case "invalid_request", "unsupported_grant_type":
		e.Code = code
		e.msg = title + " refused the sign-in request; this is a bug in Mergepace."
	default:
		e.msg = title + " refused the sign-in; try again, or sign in again."
	}
	return e
}
