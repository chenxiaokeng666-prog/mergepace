// Package oidc is the identity provider adapter for any OpenID Connect
// provider (docs/design/access, "Identity providers" and "Entra details"):
// one adapter, configured per provider with its issuer address, client ID
// and secret, the tenants or domains allowed, and the claim that lists a
// person's groups. Nothing outside this package names a provider.
//
// It reads the provider's discovery document
// (/.well-known/openid-configuration) through integration.Client, makes
// the sign-in link and exchanges the code through oauthclient (PKCE, state
// and a nonce), and checks the ID token with idtoken. What comes back is
// the verified Identity: issuer, stable subject, display name, and groups,
// which are "unknown" (never "none") when the provider left them out.
//
// Microsoft Entra: one multi-tenant app can serve many companies. Its
// discovery document names the issuer with a {tenantid} placeholder; the
// tenant of each token is checked against the allowed tenants before the
// token's issuer is checked, and a person is keyed by their tenant and
// object ID (tid and oid), never an email. When a person is in too many
// groups, Entra leaves them out of the token and says so (the "_claim_names"
// overage claim): the groups are then unknown, for a later read from
// Microsoft Graph.
//
// Nothing here logs; no error holds a token, the code, the verifier, the
// nonce, the client secret or the provider's own text.
package oidc

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mergepace/mergepace/internal/integration"
	"github.com/mergepace/mergepace/internal/integration/idtoken"
	"github.com/mergepace/mergepace/internal/integration/oauthclient"
)

// Name is the adapter's registered name.
const Name = "oidc"

// The option and secret keys.
const (
	OptionIssuer     = "issuer"
	OptionClientID   = "client_id"
	OptionTenants    = "tenants"
	OptionDomains    = "domains"
	OptionGroupClaim = "group_claim"
	SecretClient     = "client_secret"
)

// The limits.
const (
	// DefaultGroupClaim is the claim that lists a person's groups when
	// none is set.
	DefaultGroupClaim = "groups"
	// MaxGroups is the most groups read from one token: a token with more
	// gives unknown groups, never a part of them.
	MaxGroups = 1000
	// maxGroupLen is the longest group ID read; a longer one makes the
	// groups unknown.
	maxGroupLen = 256
	// maxName is the longest display name kept, in characters.
	maxName = 200
	// DiscoveryMaxAge is how long a read discovery document is used
	// before the next sign-in reads it again.
	DiscoveryMaxAge = 24 * time.Hour
	// discoveryRetry is the shortest time between two reads of a
	// discovery document that failed, so a broken provider isn't asked on
	// every sign-in.
	discoveryRetry = time.Minute
	// tenantPlaceholder is where a multi-tenant issuer names the tenant.
	tenantPlaceholder = "{tenantid}"
	// The claims a tenant-checked token names its tenant and its person
	// with (Microsoft Entra's).
	tenantClaim = "tid"
	objectClaim = "oid"
)

// Scopes are what every sign-in asks for: the ID token, the person's name
// and their email (for the domain check).
var Scopes = []string{"openid", "profile", "email"}

// Kind is the adapter: its Spec, and the Providers it makes.
type Kind struct {
	// Client makes the providers' calls (discovery, keys, the code
	// exchange).
	Client *integration.Client
}

// Name is the registered name.
func (*Kind) Name() string { return Name }

// Spec describes the adapter.
func (*Kind) Spec() integration.Spec { return spec }

var spec = integration.Spec{
	Name:  Name,
	Title: "Your company",
	Area:  integration.AreaIdentity,
	Docs:  "docs/company-sign-in.md",
	Options: []integration.Option{
		{
			Key: OptionIssuer, Label: "Sign-in address", Kind: integration.OptionURL,
			Help:     "Your company's sign-in (issuer) address, e.g. https://login.example.com/your-company. Mergepace reads the rest from it.",
			Validate: checkIssuer,
		},
		{
			Key: OptionClientID, Label: "Client ID", Kind: integration.OptionText,
			Help:     "The ID of the app you made for Mergepace at your company's sign-in.",
			Validate: checkClientID,
		},
		{
			Key: OptionTenants, Label: "Allowed tenants", Kind: integration.OptionList,
			Help:     "Only for a sign-in that serves several companies: the tenant IDs whose people may sign in, one per line.",
			Validate: checkTenant,
		},
		{
			Key: OptionDomains, Label: "Allowed domains", Kind: integration.OptionList,
			Help:     "Leave empty to allow everyone your sign-in lets in; or only people of these domains, one per line, e.g. example.com.",
			Validate: checkDomain,
		},
		{
			Key: OptionGroupClaim, Label: "Group claim", Kind: integration.OptionText,
			Help:     "The claim of the sign-in that lists a person's groups. Leave it as groups unless your sign-in uses another.",
			Default:  DefaultGroupClaim,
			Validate: checkClaimName,
		},
	},
	Secrets: []integration.SecretSpec{{
		Key: SecretClient, Label: "Client secret",
		Help: "The secret of the app you made for Mergepace, from the same page as its client ID.",
	}},
}

func checkIssuer(v string) error {
	if err := integration.CheckPublicURL(v); err != nil {
		return err
	}
	if u, _ := url.Parse(v); u.RawQuery != "" || u.ForceQuery {
		return errors.New("take the ?part off the end of the address; give the sign-in address alone")
	}
	return nil
}

func checkClientID(v string) error {
	if strings.TrimSpace(v) == "" || len(v) > 200 || strings.ContainsAny(v, " \t") {
		return errors.New("give the app's client ID as your company's sign-in shows it, on one line without spaces")
	}
	return nil
}

func checkTenant(v string) error {
	if !validTenant(v) {
		return errors.New("a tenant ID is letters, digits and -, e.g. 72f988bf-86f1-41af-91ab-2d7cd011db47")
	}
	return nil
}

func validTenant(v string) bool {
	if v == "" || len(v) > 100 {
		return false
	}
	for _, r := range v {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '.') {
			return false
		}
	}
	return true
}

func checkDomain(v string) error {
	d := normDomain(v)
	if d == "" || len(d) > 253 || !strings.Contains(d, ".") || strings.HasPrefix(d, ".") || strings.Contains(d, "..") {
		return errors.New("give a domain such as example.com, without @ or https://")
	}
	for _, r := range d {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '.') {
			return errors.New("give a domain such as example.com, without @ or https://")
		}
	}
	return nil
}

func normDomain(v string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(v)), ".")
}

func checkClaimName(v string) error {
	if v == "" || len(v) > 100 {
		return errors.New("give the claim's name, e.g. groups")
	}
	for _, r := range v {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_-.:/", r)) {
			return errors.New("a claim's name is letters, digits and _ - . : /, e.g. groups")
		}
	}
	return nil
}

// Settings are one provider's settings, as SettingsFrom reads them from
// its saved options.
type Settings struct {
	Issuer   string
	ClientID string
	// Tenants are the allowed tenants; none for a sign-in that serves one
	// company. With tenants, each token's tenant must be one of them and
	// a person is keyed by tenant and object ID.
	Tenants []string
	// Domains are the allowed domains; none allows everyone the provider
	// signs in.
	Domains []string
	// GroupClaim is the claim that lists a person's groups.
	GroupClaim string
}

// SettingsFrom checks the options a person gave (Spec.CheckOptions) and
// reads them as Settings. The issuer and the client ID are needed.
func SettingsFrom(options map[string]string) (Settings, error) {
	v, err := spec.CheckOptions(options)
	if err != nil {
		return Settings{}, err
	}
	if v[OptionIssuer] == "" || v[OptionClientID] == "" {
		return Settings{}, errors.New("Give your company's sign-in address and the app's client ID, then save again.")
	}
	s := Settings{Issuer: v[OptionIssuer], ClientID: v[OptionClientID], GroupClaim: v[OptionGroupClaim]}
	if t := v[OptionTenants]; t != "" {
		s.Tenants = strings.Split(t, "\n")
	}
	if d := v[OptionDomains]; d != "" {
		s.Domains = strings.Split(d, "\n")
	}
	return s, nil
}

// Pending is a sign-in in progress: keep it (sealed or signed, bound to
// the session that started it) until the person comes back, then give it
// to Finish. Its String, GoString, Format and LogValue never show it.
type Pending struct {
	State    string
	Verifier string
	Nonce    string
}

const hidden = "oidc.Pending{hidden}"

func (Pending) String() string               { return hidden }
func (Pending) GoString() string             { return hidden }
func (Pending) LogValue() slog.Value         { return slog.StringValue(hidden) }
func (p Pending) Format(f fmt.State, _ rune) { fmt.Fprint(f, hidden) }

// NewPending starts a sign-in: a new state, PKCE verifier and nonce.
func NewPending() Pending {
	return Pending{State: oauthclient.NewState(), Verifier: oauthclient.NewVerifier(), Nonce: oauthclient.NewNonce()}
}

// Groups are the groups a person is in, as the token says.
type Groups struct {
	// Known is false when the token doesn't say (the provider left them
	// out, or they can't be read): then no group grant may match, and the
	// groups must be read another way. Never read !Known as "in no group".
	Known bool
	// IDs are the groups' stable IDs, sorted, when Known.
	IDs []string
}

// Identity is who signed in, from a verified ID token.
type Identity struct {
	// Issuer is the token's verified issuer (for a tenant-checked sign-in,
	// the tenant's own issuer).
	Issuer string
	// Subject is the person's stable ID at the issuer: with allowed
	// tenants, the object ID; otherwise the token's subject. Together with
	// the provider's settings ID and Issuer, it is what an identity is
	// keyed on; never an email.
	Subject string
	// Tenant is the token's tenant when the sign-in checks tenants; ""
	// otherwise.
	Tenant string
	// Name is a display name (the token's name, username or email, in
	// that order), for display only: it is the provider's text.
	Name   string
	Groups Groups
}

// Reason is what refused a sign-in, for callers and tests; the error's
// message says it in plain words.
type Reason string

// The reasons.
const (
	ReasonSetup     Reason = "setup"     // the settings are incomplete or the provider's discovery can't be used
	ReasonState     Reason = "state"     // the person came back from a sign-in this one didn't start
	ReasonNoIDToken Reason = "no_token"  // the provider answered without an ID token
	ReasonToken     Reason = "token"     // the ID token didn't pass (idtoken says why)
	ReasonTenant    Reason = "tenant"    // a tenant that isn't allowed, or none
	ReasonDomain    Reason = "domain"    // a domain that isn't allowed, or none
	ReasonSubject   Reason = "subject"   // the token doesn't say who signed in
	ReasonProvider  Reason = "provider"  // the provider couldn't be reached or refused
	ReasonDiscovery Reason = "discovery" // the discovery document can't be read or used
)

// Error is a sign-in that didn't work, in plain words that say what to do.
// It never holds a token, a code, a verifier, a nonce, a secret or the
// provider's own text.
type Error struct {
	Reason Reason
	msg    string
	err    error
}

func (e *Error) Error() string { return e.msg }

// Unwrap is the cause: an *idtoken.Error, an *oauthclient.Error, an
// *integration.Error, or nil.
func (e *Error) Unwrap() error { return e.err }

// ReasonOf is err's Reason, or "" when err isn't an *Error.
func ReasonOf(err error) Reason {
	var e *Error
	if errors.As(err, &e) {
		return e.Reason
	}
	return ""
}

func fail(r Reason, msg string) *Error { return &Error{Reason: r, msg: msg} }

// Provider is one configured provider. Make it once per settings (with
// Kind.Provider) and keep it: it keeps the provider's discovery document
// and keys, so a sign-in reads them only when they are old or unknown. It
// is safe for concurrent use.
type Provider struct {
	Settings Settings
	// ClientSecret answers the app's secret, read only for the call that
	// sends it; nil for an app with no secret (PKCE alone).
	ClientSecret func(ctx context.Context) (string, error)
	// RedirectURL is Mergepace's own return address.
	RedirectURL string
	// Client makes the calls.
	Client *integration.Client

	// read is held while the discovery document is read, so sign-ins
	// waiting on the same read don't start another.
	read sync.Mutex
	mu   sync.Mutex
	disc *discovered
	// tried is when the latest read started, good or not.
	tried time.Time
	// failed is the latest read's error, while it is within
	// discoveryRetry of tried.
	failed error
}

// Provider makes a Provider for settings s through the Kind's client.
func (k *Kind) Provider(s Settings, secret func(ctx context.Context) (string, error), redirectURL string) *Provider {
	return &Provider{Settings: s, ClientSecret: secret, RedirectURL: redirectURL, Client: k.Client}
}

// discovered is what a discovery document said, checked.
type discovered struct {
	issuer    string // the issuer tokens carry, maybe with the tenant placeholder
	authorize string
	token     string
	keys      *idtoken.Keys
	readAt    time.Time
}

func (p *Provider) now() time.Time {
	if p.Client != nil && p.Client.Now != nil {
		return p.Client.Now()
	}
	return time.Now()
}

func (p *Provider) title() string {
	if p.Client != nil && p.Client.Title != "" {
		return p.Client.Title
	}
	return "Your company's sign-in"
}

// check refuses settings a sign-in can't use.
func (p *Provider) check() error {
	if p.Client == nil {
		return fail(ReasonSetup, "Mergepace couldn't start the sign-in (no client); this is a bug in Mergepace.")
	}
	s := p.Settings
	if checkIssuer(s.Issuer) != nil || checkClientID(s.ClientID) != nil {
		return fail(ReasonSetup, "This company sign-in isn't set up completely (its sign-in address or client ID is missing or wrong). Finish its settings, then sign in again.")
	}
	if p.Settings.GroupClaim != "" && checkClaimName(p.Settings.GroupClaim) != nil {
		return fail(ReasonSetup, "This company sign-in's group claim isn't a claim name. Fix it in its settings, then sign in again.")
	}
	for _, t := range s.Tenants {
		if !validTenant(t) {
			return fail(ReasonSetup, "One of this company sign-in's allowed tenants isn't a tenant ID. Fix it in its settings, then sign in again.")
		}
	}
	for _, d := range s.Domains {
		if checkDomain(d) != nil {
			return fail(ReasonSetup, "One of this company sign-in's allowed domains isn't a domain. Fix it in its settings, then sign in again.")
		}
	}
	return nil
}

// document is a discovery document's fields this adapter reads.
type document struct {
	Issuer    string `json:"issuer"`
	Authorize string `json:"authorization_endpoint"`
	Token     string `json:"token_endpoint"`
	JWKS      string `json:"jwks_uri"`
}

// discover answers the provider's checked discovery document, read again
// when it is older than DiscoveryMaxAge, and not more than once a minute
// after a read that failed.
func (p *Provider) discover(ctx context.Context) (*discovered, error) {
	if err := p.check(); err != nil {
		return nil, err
	}
	p.read.Lock()
	defer p.read.Unlock()
	now := p.now()
	p.mu.Lock()
	d, tried, failed := p.disc, p.tried, p.failed
	p.mu.Unlock()
	if d != nil && now.Sub(d.readAt) < DiscoveryMaxAge && !now.Before(d.readAt) {
		return d, nil
	}
	if failed != nil && now.Sub(tried) < discoveryRetry && !now.Before(tried) {
		return nil, failed
	}
	p.mu.Lock()
	p.tried = now
	p.mu.Unlock()
	nd, err := p.readDiscovery(ctx, d)
	p.mu.Lock()
	defer p.mu.Unlock()
	if err != nil {
		// A document that can't be used is kept for discoveryRetry; a
		// failed read (a rate limit, an outage) isn't: the client already
		// backs those off itself.
		var ie *integration.Error
		if !errors.As(err, &ie) {
			p.failed = err
		}
		return nil, err
	}
	p.disc, p.failed = nd, nil
	return nd, nil
}

func (p *Provider) readDiscovery(ctx context.Context, old *discovered) (*discovered, error) {
	base := strings.TrimSuffix(p.Settings.Issuer, "/")
	var doc document
	if _, err := p.Client.JSON(ctx, integration.Request{URL: base + "/.well-known/openid-configuration"}, nil, &doc); err != nil {
		return nil, &Error{Reason: ReasonProvider, msg: p.title() + " couldn't be read: " + err.Error(), err: err}
	}
	bad := func(what string) error {
		return fail(ReasonDiscovery, p.title()+"'s settings document can't be used ("+what+"). Check the sign-in address in this sign-in's settings.")
	}
	for _, e := range []struct{ what, v string }{
		{"its sign-in page", doc.Authorize}, {"its token address", doc.Token}, {"its keys address", doc.JWKS},
	} {
		if !httpsURL(e.v) {
			return nil, bad(e.what + " isn't an https:// address")
		}
	}
	issuer, err := p.checkDocIssuer(doc.Issuer)
	if err != nil {
		return nil, err
	}
	keys := &idtoken.Keys{Client: p.Client, URL: doc.JWKS}
	if old != nil && old.keys.URL == doc.JWKS {
		keys = old.keys // keep the keys already read
	}
	return &discovered{issuer: issuer, authorize: doc.Authorize, token: doc.Token, keys: keys, readAt: p.now()}, nil
}

// checkDocIssuer checks the discovery document's issuer: the sign-in
// address itself (a trailing / aside), or, for a sign-in that serves
// several tenants, the same host's address with the tenant placeholder in
// it, which needs allowed tenants.
func (p *Provider) checkDocIssuer(iss string) (string, error) {
	trim := func(s string) string { return strings.TrimSuffix(s, "/") }
	if iss != "" && trim(iss) == trim(p.Settings.Issuer) {
		return iss, nil
	}
	if strings.Count(iss, tenantPlaceholder) == 1 {
		got, err1 := url.Parse(strings.Replace(iss, tenantPlaceholder, "t", 1))
		want, err2 := url.Parse(p.Settings.Issuer)
		if err1 == nil && err2 == nil && got.Scheme == "https" && strings.EqualFold(got.Host, want.Host) {
			if len(p.Settings.Tenants) == 0 {
				return "", fail(ReasonSetup, "This sign-in serves several companies: list the tenants whose people may sign in under Allowed tenants, then sign in again.")
			}
			return iss, nil
		}
	}
	return "", fail(ReasonDiscovery, p.title()+"'s settings document names another issuer than the sign-in address. Check the sign-in address in this sign-in's settings.")
}

func httpsURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil && u.Fragment == "" &&
		strings.IndexFunc(raw, func(r rune) bool { return unicode.IsControl(r) || r == ' ' }) < 0
}

func (p *Provider) oauth(d *discovered) oauthclient.Config {
	return oauthclient.Config{
		AuthorizeURL: d.authorize, TokenURL: d.token, ClientID: p.Settings.ClientID,
		ClientSecret: p.ClientSecret, Scopes: Scopes, RedirectURL: p.RedirectURL, Client: p.Client,
	}
}

// SignInLink is the address to send the person to, for the sign-in
// pending started (from NewPending).
func (p *Provider) SignInLink(ctx context.Context, pending Pending) (string, error) {
	if pending.Nonce == "" {
		return "", fail(ReasonSetup, "Mergepace couldn't start the sign-in (no nonce: use NewPending); this is a bug in Mergepace.")
	}
	d, err := p.discover(ctx)
	if err != nil {
		return "", err
	}
	link, err := p.oauth(d).AuthURLNonce(pending.State, pending.Verifier, pending.Nonce)
	if err != nil {
		return "", &Error{Reason: ReasonSetup, msg: err.Error(), err: err}
	}
	return link, nil
}

// Finish ends the sign-in pending started: state and code are what the
// person came back with. It checks the state, exchanges the code, checks
// the ID token, and the tenant and domain, and answers who signed in.
func (p *Provider) Finish(ctx context.Context, pending Pending, state, code string) (Identity, error) {
	if pending.State == "" || pending.Nonce == "" || subtle.ConstantTimeCompare([]byte(state), []byte(pending.State)) != 1 {
		return Identity{}, fail(ReasonState, "This sign-in wasn't started here, or has ended. Start the sign-in again from Mergepace.")
	}
	d, err := p.discover(ctx)
	if err != nil {
		return Identity{}, err
	}
	tok, err := p.oauth(d).Exchange(ctx, code, pending.Verifier)
	if err != nil {
		return Identity{}, &Error{Reason: ReasonProvider, msg: err.Error(), err: err}
	}
	if tok.IDToken == "" {
		return Identity{}, fail(ReasonNoIDToken, p.title()+" signed in without an ID token. Check that the app you made for Mergepace is an OpenID Connect app, then sign in again.")
	}
	claims, err := p.verify(ctx, d, tok.IDToken, pending.Nonce)
	if err != nil {
		return Identity{}, err
	}
	return p.identity(claims)
}

// verify checks the ID token. For a multi-tenant issuer, the token's
// tenant must be an allowed one before its issuer is built from it; the
// token is then checked against that issuer, so a token naming another
// tenant than its own issuer is refused.
func (p *Provider) verify(ctx context.Context, d *discovered, raw, nonce string) (*idtoken.Claims, error) {
	issuer := d.issuer
	if strings.Contains(issuer, tenantPlaceholder) {
		tid, ok := unverifiedTenant(raw)
		if !ok || !p.tenantAllowed(tid) {
			return nil, refusedTenant()
		}
		issuer = strings.Replace(issuer, tenantPlaceholder, tid, 1)
	}
	v := &idtoken.Verifier{Issuer: issuer, Audience: p.Settings.ClientID, Keys: d.keys, Now: p.now}
	claims, err := v.Verify(ctx, raw, nonce)
	if err != nil {
		return nil, &Error{Reason: ReasonToken, msg: err.Error(), err: err}
	}
	return claims, nil
}

func refusedTenant() error {
	return fail(ReasonTenant, "Your company's tenant may not sign in to this Mergepace organization. Ask an Owner to add your tenant to its company sign-in, or sign in with your own company's sign-in.")
}

// unverifiedTenant reads the tenant claim of a token not checked yet, only
// to choose the issuer it is checked against.
func unverifiedTenant(raw string) (string, bool) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 || len(raw) > idtoken.MaxTokenLen {
		return "", false
	}
	b, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", false
	}
	var c map[string]any
	if json.Unmarshal(b, &c) != nil {
		return "", false
	}
	tid, _ := c[tenantClaim].(string)
	return tid, validTenant(tid)
}

func (p *Provider) tenantAllowed(tid string) bool {
	if tid == "" {
		return false
	}
	return slices.ContainsFunc(p.Settings.Tenants, func(t string) bool { return strings.EqualFold(t, tid) })
}

// identity reads who signed in from verified claims, refusing a tenant or
// a domain that isn't allowed.
func (p *Provider) identity(c *idtoken.Claims) (Identity, error) {
	id := Identity{Issuer: c.Issuer, Subject: c.Subject}
	if len(p.Settings.Tenants) > 0 {
		tid, _ := c.Values[tenantClaim].(string)
		if !p.tenantAllowed(tid) {
			return Identity{}, refusedTenant()
		}
		oid, _ := c.Values[objectClaim].(string)
		if strings.TrimSpace(oid) == "" {
			return Identity{}, fail(ReasonSubject, "Your company's sign-in didn't say which account signed in (no object ID). Sign in again; if it keeps happening, ask whoever runs your company's sign-in.")
		}
		id.Tenant, id.Subject = tid, oid
	}
	if len(p.Settings.Domains) > 0 {
		d, ok := domainOf(c.Values)
		if !ok || !slices.ContainsFunc(p.Settings.Domains, func(a string) bool { return normDomain(a) == d }) {
			return Identity{}, fail(ReasonDomain, "Your account's domain may not sign in to this Mergepace organization. Sign in with an account of your company's domain, or ask an Owner to allow yours.")
		}
	}
	id.Name = displayName(c.Values)
	claim := p.Settings.GroupClaim
	if claim == "" {
		claim = DefaultGroupClaim
	}
	id.Groups = groupsOf(c.Values, claim)
	return id, nil
}

// domainOf is the person's domain: the token's hosted domain (hd), or,
// without one, the domain of its email when the provider says that email
// is verified. ok false when neither says.
func domainOf(v map[string]any) (string, bool) {
	if raw, has := v["hd"]; has {
		hd, _ := raw.(string)
		hd = normDomain(hd)
		return hd, hd != ""
	}
	if !isTrue(v["email_verified"]) {
		return "", false
	}
	email, _ := v["email"].(string)
	at := strings.LastIndexByte(email, '@')
	if at <= 0 || at == len(email)-1 {
		return "", false
	}
	return normDomain(email[at+1:]), true
}

func isTrue(v any) bool {
	switch b := v.(type) {
	case bool:
		return b
	case string:
		return b == "true"
	}
	return false
}

// displayName is the first of name, preferred_username and email that is
// set, on one line, at most maxName characters.
func displayName(v map[string]any) string {
	for _, k := range []string{"name", "preferred_username", "email"} {
		s, _ := v[k].(string)
		s = strings.Map(func(r rune) rune {
			if unicode.IsControl(r) || unicode.In(r, unicode.Cf) {
				return -1
			}
			return r
		}, s)
		s = strings.Join(strings.Fields(s), " ")
		if s == "" || !utf8.ValidString(s) {
			continue
		}
		if r := []rune(s); len(r) > maxName {
			s = string(r[:maxName])
		}
		return s
	}
	return ""
}

// groupsOf reads the groups claim. They are unknown when the provider says
// it left them out (an overage claim: claim in _claim_names, or hasgroups),
// when the claim is missing, or when it can't be read whole.
func groupsOf(v map[string]any, claim string) Groups {
	if names, ok := v["_claim_names"].(map[string]any); ok {
		if _, over := names[claim]; over {
			return Groups{}
		}
	}
	if isTrue(v["hasgroups"]) {
		return Groups{}
	}
	var list []any
	switch g := v[claim].(type) {
	case []any:
		list = g
	case string:
		list = []any{g}
	default:
		return Groups{}
	}
	if len(list) > MaxGroups {
		return Groups{}
	}
	ids := make([]string, 0, len(list))
	for _, x := range list {
		s, ok := x.(string)
		if !ok || s == "" || len(s) > maxGroupLen || strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.In(r, unicode.Cf) }) >= 0 {
			return Groups{}
		}
		ids = append(ids, s)
	}
	slices.Sort(ids)
	return Groups{Known: true, IDs: slices.Compact(ids)}
}
