package azuredevops

// Sign-in with Azure DevOps (docs/design/hosts, section 1, "Connecting a
// host"): Microsoft Entra ID's v2 sign-in for the configured tenant, asking
// only to read the person's Azure DevOps profile, and the "who signed in"
// read of that profile. The flow itself is the shared OAuth client's
// (internal/integration/oauthclient). Routes, accounts, storing tokens and
// the lock that keeps a refresh to one at a time come with the wiring.

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"unicode"

	"github.com/mergepace/mergepace/internal/integration"
	"github.com/mergepace/mergepace/internal/integration/oauthclient"
)

// loginBase is Microsoft Entra ID's sign-in service; the tenant follows.
const loginBase = "https://login.microsoftonline.com/"

// profileURL is the signed-in person's own Azure DevOps profile.
const profileURL = "https://app.vssps.visualstudio.com/_apis/profile/profiles/me"

// resourceID is Azure DevOps's application ID in Microsoft Entra ID: its
// scopes are named after it.
const resourceID = "499b84ac-1321-427f-aa17-267ca6975798"

// signInScopes are what the sign-in asks for: reading the person's own
// profile (vso.profile, the narrowest Azure DevOps scope), and
// offline_access, which gives no access of its own but makes Entra ID
// answer with a refresh token.
var signInScopes = []string{resourceID + "/vso.profile", "offline_access"}

// defaultTenant takes work and school accounts of any tenant, and
// personal Microsoft accounts.
const defaultTenant = "common"

// SignInConfig is the server's sign-in app in Microsoft Entra ID.
type SignInConfig struct {
	// Tenant is the Entra ID tenant people sign in with: its ID, one of
	// its domain names, or "common", "organizations" or "consumers".
	// "common" when empty.
	Tenant string
	// ClientID is the app's (client) ID.
	ClientID string
	// ClientSecret answers the app's secret for the call that sends it;
	// nil for an app with none.
	ClientSecret func(ctx context.Context) (string, error)
	// RedirectURL is Mergepace's address Entra ID sends the person back
	// to.
	RedirectURL string
}

// tenantName is a tenant as it may stand in an address: a GUID, a domain
// name, or one of Entra ID's own names, which are single labels.
var tenantName = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*$`)

// errTenant is a configured tenant that can't be one.
var errTenant = errors.New("the Azure DevOps sign-in's tenant must be a tenant ID, one of its domain names, or common: check it in the server's file")

// SignIn is the sign-in on the shared OAuth client: Entra ID's v2
// authorize and token addresses for c's tenant, the profile-only scope,
// and refresh tokens that Entra ID replaces on every use. Its calls go
// through the adapter's own client.
func (a *Adapter) SignIn(c SignInConfig) (oauthclient.Config, error) {
	tenant := c.Tenant
	if tenant == "" {
		tenant = defaultTenant
	}
	if len(tenant) > 253 || !tenantName.MatchString(tenant) {
		return oauthclient.Config{}, errTenant
	}
	base := loginBase + tenant + "/oauth2/v2.0/"
	return oauthclient.Config{
		AuthorizeURL:   base + "authorize",
		TokenURL:       base + "token",
		ClientID:       c.ClientID,
		ClientSecret:   c.ClientSecret,
		Scopes:         append([]string(nil), signInScopes...),
		RedirectURL:    c.RedirectURL,
		RotatesRefresh: true,
		Client:         a.http,
	}, nil
}

// errProfile is a profile answer Mergepace can't use to say who signed in.
var errProfile = errors.New("Azure DevOps didn't say which account signed in: sign in again")

// errSignInRefused is a signed-in person's token that Azure DevOps
// doesn't take. It wraps oauthclient.ErrSignInAgain.
var errSignInRefused = &signInError{msg: "Azure DevOps didn't take your sign-in: sign in again"}

type signInError struct{ msg string }

func (e *signInError) Error() string { return e.msg }
func (e *signInError) Unwrap() error { return oauthclient.ErrSignInAgain }

// Identity reads who signed in with accessToken (a token from SignIn):
// their Azure DevOps profile's stable ID, sign-in name (the email address
// Role and OwnerRole take) and display name. Anything it can't read is an
// error: no token, a refused token, an ID that isn't one or a sign-in name
// that can't be one. No error holds the token.
func (a *Adapter) Identity(ctx context.Context, accessToken string) (oauthclient.Identity, error) {
	return a.identityAt(ctx, profileURL, accessToken)
}

// identityAt is Identity with the profile read from u.
func (a *Adapter) identityAt(ctx context.Context, u, accessToken string) (oauthclient.Identity, error) {
	if accessToken == "" || strings.ContainsFunc(accessToken, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		return oauthclient.Identity{}, errSignInRefused
	}
	var p struct {
		ID           string `json:"id"`
		DisplayName  string `json:"displayName"`
		EmailAddress string `json:"emailAddress"`
	}
	if _, err := a.sendAs(ctx, "Bearer "+accessToken, http.MethodGet, u, nil, true, nil, &p); err != nil {
		var e *integration.Error
		if errors.Is(err, errSignIn) || (errors.As(err, &e) && (e.Status == http.StatusUnauthorized || e.Status == http.StatusForbidden)) {
			return oauthclient.Identity{}, errSignInRefused
		}
		return oauthclient.Identity{}, err // the client's errors hold no secret
	}
	if !guid.MatchString(p.ID) || !validLogin(p.EmailAddress) {
		return oauthclient.Identity{}, errProfile
	}
	id := oauthclient.Identity{ID: strings.ToLower(p.ID), Login: p.EmailAddress, Name: displayName(p.DisplayName)}
	if err := id.Check(); err != nil {
		return oauthclient.Identity{}, err
	}
	return id, nil
}

// displayName is a profile's display name as it may be shown: trimmed, at
// most 256 bytes, "" when it holds control characters (outside text, shown
// only as a name).
func displayName(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 256 || strings.ContainsFunc(s, unicode.IsControl) {
		return ""
	}
	return s
}
