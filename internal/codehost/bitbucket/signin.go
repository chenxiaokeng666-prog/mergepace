package bitbucket

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mergepace/mergepace/internal/integration"
	"github.com/mergepace/mergepace/internal/integration/oauthclient"
)

// Sign-in with Bitbucket Cloud (docs/design/hosts, section 1, "Connecting
// a host"): its OAuth addresses and the "who signed in" read, on the shared
// sign-in client. Routes, accounts, storing tokens and the refresh lock
// come with the wiring.

// signInScope is all the sign-in asks for: reading the account itself.
const signInScope = "account"

// SignInApp is Mergepace's OAuth consumer on Bitbucket Cloud, as the
// server's operator sets it.
type SignInApp struct {
	// ClientID is the consumer's key.
	ClientID string
	// ClientSecret answers the consumer's secret, read only for the call
	// that sends it.
	ClientSecret func(ctx context.Context) (string, error)
	// RedirectURL is Mergepace's own address Bitbucket sends the person
	// back to.
	RedirectURL string
}

// SignIn is the sign-in for app: Bitbucket Cloud's authorize and token
// addresses on the adapter's web address, only the read-only account
// scope, and the adapter's own client for the token calls. Bitbucket Cloud
// replaces the refresh token on every use, so a refresh answered without a
// new one is an error and the caller refreshes one at a time. Its token
// address takes the consumer's key and secret as HTTP Basic.
func (a *Adapter) SignIn(app SignInApp) oauthclient.Config {
	return oauthclient.Config{
		AuthorizeURL:   a.web + "/site/oauth2/authorize",
		TokenURL:       a.web + "/site/oauth2/access_token",
		ClientID:       app.ClientID,
		ClientSecret:   app.ClientSecret,
		Scopes:         []string{signInScope},
		RedirectURL:    app.RedirectURL,
		ClientAuth:     oauthclient.AuthBasic,
		RotatesRefresh: true,
		Client:         a.client,
	}
}

// signInError is a "who signed in" read that failed, in plain words. It
// never holds the token or Bitbucket's own text.
type signInError struct {
	msg string
	err error
}

func (e *signInError) Error() string { return e.msg }
func (e *signInError) Unwrap() error { return e.err }

var (
	errNoAccessToken = &signInError{msg: "Bitbucket sent no sign-in token back; sign in again.", err: oauthclient.ErrSignInAgain}
	errSignInRefused = &signInError{msg: "Bitbucket refused the sign-in: it has ended or doesn't allow reading the account. Sign in again.", err: oauthclient.ErrSignInAgain}
	errNoAccount     = &signInError{msg: "Bitbucket didn't say which account signed in; sign in again."}
)

// meJSON is /2.0/user's answer.
type meJSON struct {
	Type        string `json:"type"`
	UUID        string `json:"uuid"`
	Nickname    string `json:"nickname"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
}

// Identity reads who signed in with accessToken (from the sign-in's
// exchange) from /2.0/user: its UUID, as Bitbucket writes it, is the
// stable ID (a login Role takes); Login is the account's nickname (its username when it
// has no nickname) and Name its display name, both "" when unusable.
//
// It fails closed: a refused token (wrapping oauthclient.ErrSignInAgain),
// an answer it can't read, one that isn't a user or has no valid UUID is
// an error and no Identity.
func (a *Adapter) Identity(ctx context.Context, accessToken string) (oauthclient.Identity, error) {
	if accessToken == "" {
		return oauthclient.Identity{}, errNoAccessToken
	}
	r := integration.Request{Method: http.MethodGet, URL: a.url("user"),
		Header: http.Header{"Authorization": {"Bearer " + accessToken}}}
	var u meJSON
	if _, err := a.client.JSON(ctx, r, nil, &u); err != nil {
		var ie *integration.Error
		if errors.As(err, &ie) && !ie.RateLimited && (ie.Status == http.StatusUnauthorized || ie.Status == http.StatusForbidden) {
			return oauthclient.Identity{}, errSignInRefused
		}
		return oauthclient.Identity{}, err
	}
	if u.Type != "user" || !uuid.MatchString(u.UUID) {
		return oauthclient.Identity{}, errNoAccount
	}
	login := text(u.Nickname)
	if login == "" {
		login = text(u.Username)
	}
	id := oauthclient.Identity{ID: u.UUID, Login: login, Name: text(u.DisplayName)}
	if err := id.Check(); err != nil {
		return oauthclient.Identity{}, err
	}
	return id, nil
}

// maxText bounds a login or name read from Bitbucket, in characters.
const maxText = 100

// text is outside text to show as a login or name: trimmed, and "" when it
// isn't valid UTF-8, holds a control or invisible formatting character, or
// is longer than maxText.
func text(s string) string {
	s = strings.TrimSpace(s)
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > maxText {
		return ""
	}
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ""
		}
	}
	return s
}
