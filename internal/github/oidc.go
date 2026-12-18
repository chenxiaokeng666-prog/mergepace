package github

// CI sign-in with GitHub Actions' identity tokens (docs/design/launch, "CI
// jobs sign in to Mergepace without a key"). Only this file knows GitHub's
// claim names: it checks a job's OpenID Connect token offline and hands the
// core what it needs, in neutral words (agenttoken.CIJob, CIRepo).

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/integration"
)

// IssuersEnv names the server setting that fixes the identity token
// issuers, comma separated (e.g. an Enterprise Cloud account's own
// issuer). Without it, the issuer of the configured GitHub host is used.
const IssuersEnv = "MERGEPACE_GITHUB_OIDC_ISSUERS"

// Limits of the identity token checks.
const (
	// KeysRefreshEvery is the least time between two reads of an issuer's
	// keys when a token names a key ID not seen yet.
	KeysRefreshEvery = time.Minute
	// KeysKeepFor is how long keys read are used before they are read again.
	KeysKeepFor = time.Hour
	// KeysMaxAge is how long keys last read are used at most while the
	// issuer can't be read: older keys are dropped, so tokens are refused
	// (try later) until the issuer answers again.
	KeysMaxAge = 24 * time.Hour
	// BotMissFor is how long an answer that doesn't give the App's bot
	// account (another login, or no ID) is kept before GitHub is asked
	// again, so each token doesn't read it again.
	BotMissFor = 5 * time.Minute
	// maxIDToken bounds a token's size, in bytes.
	maxIDToken = 8 << 10
	// maxIssuerKeys bounds the keys kept per issuer.
	maxIssuerKeys = 20
	// clockSkew is how far a token's times may be off this server's clock.
	clockSkew = time.Minute
)

// Errors from IDTokens.Check. Their messages are plain words for the job's
// log; none holds the token.
var (
	ErrIDToken        = &agenttoken.CIError{Msg: "this isn't a valid CI identity token: check that the job asks for one (permissions: id-token: write)"}
	ErrIDTokenIssuer  = &agenttoken.CIError{Msg: "this identity token comes from an issuer this Mergepace server doesn't accept; whoever runs it sets " + IssuersEnv}
	ErrIDTokenKey     = &agenttoken.CIError{Msg: "this identity token is signed with a key its issuer doesn't publish (or not yet); try again in a minute", TryLater: true}
	ErrIDTokenSig     = &agenttoken.CIError{Msg: "this identity token's signature doesn't match its issuer's key"}
	ErrIDTokenExpired = &agenttoken.CIError{Msg: "this identity token has expired (or isn't valid yet): ask for a new one right before signing in"}
	ErrIDTokenAud     = &agenttoken.CIError{Msg: "this identity token is for another audience: ask for it with this Mergepace server's address as the audience"}
	ErrKeysUnreadable = &agenttoken.CIError{Msg: "couldn't read the identity token issuer's keys just now; try again in a minute", TryLater: true}
	errBotUnreadable  = &agenttoken.CIError{Msg: "couldn't read the Mergepace App's account from GitHub just now; try again in a minute", TryLater: true}
	errRepoGone       = &agenttoken.CIError{Msg: "the Mergepace GitHub App can't see this repository (removed, or not installed on it)", NoRepo: true}
)

// DefaultIssuer is the identity token issuer of the GitHub host apiURL
// talks to: GitHub's own for github.com, the server's for GitHub
// Enterprise Server.
func DefaultIssuer(apiURL string) string {
	h := HostOf(apiURL)
	switch h {
	case "":
		return ""
	case "github.com":
		return "https://token.actions.githubusercontent.com"
	}
	return "https://" + h + "/_services/token"
}

// Issuers returns the issuers the server's operator configured
// (IssuersEnv), or the default for the GitHub host apiURL talks to. A token
// is only ever checked with the keys of one of these, never with keys from
// the address in its own iss claim.
func Issuers(apiURL string) []string {
	var out []string
	for _, s := range strings.Split(os.Getenv(IssuersEnv), ",") {
		if s = strings.TrimRight(strings.TrimSpace(s), "/"); strings.HasPrefix(s, "https://") {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		if d := DefaultIssuer(apiURL); d != "" {
			out = append(out, d)
		}
	}
	return out
}

// IDTokens checks GitHub Actions identity tokens offline: the signature
// against keys read from the configured issuers only, the audience, the
// times, and what the token says about its job. Safe for concurrent use;
// set the fields before the first call.
type IDTokens struct {
	// Issuers are the accepted issuers (Issuers): https URLs, no trailing
	// slash. A token's iss must be one of them exactly.
	Issuers []string
	// Audience is this Mergepace server's address (its public URL).
	Audience string
	// Host is the code host name the repository IDs belong to (Client.Host).
	Host string
	// HTTP reads the issuers' keys.
	HTTP *integration.Client
	// GitHub reads repositories and the App's bot account.
	GitHub *Client
	// BotLogin names the GitHub App's bot account (e.g. "mergepace[bot]");
	// a run it started is a run Mergepace started. "" when not known.
	BotLogin func(ctx context.Context) string
	// Now is the clock; time.Now when nil.
	Now func() time.Time

	mu    sync.Mutex
	keys  map[string]*issuerKeys // issuer → its keys
	botID map[string]int64       // bot login → its account ID, once read
	// botMiss holds bot logins GitHub gave no account for, and when it
	// said so (kept BotMissFor).
	botMiss map[string]time.Time
	// fetch serialises reads of keys, so a burst of unknown key IDs makes
	// one read.
	fetch sync.Mutex
}

type issuerKeys struct {
	byID map[string]*rsa.PublicKey
	read time.Time // when they were last read (or tried)
	ok   bool      // the last read worked
	good time.Time // when they were last read successfully
}

func (t *IDTokens) now() time.Time {
	if t.Now != nil {
		return t.Now()
	}
	return time.Now()
}

// claims are the parts of a GitHub Actions identity token used here.
type claims struct {
	Iss         string          `json:"iss"`
	Aud         json.RawMessage `json:"aud"`
	Exp         int64           `json:"exp"`
	Nbf         int64           `json:"nbf"`
	Iat         int64           `json:"iat"`
	Jti         string          `json:"jti"`
	Repository  string          `json:"repository"`
	RepoID      string          `json:"repository_id"`
	OwnerID     string          `json:"repository_owner_id"`
	RunID       string          `json:"run_id"`
	RunAttempt  string          `json:"run_attempt"`
	ActorID     string          `json:"actor_id"`
	EventName   string          `json:"event_name"`
	WorkflowRef string          `json:"workflow_ref"`
}

// Check verifies tok and returns what it says about its job. It never
// trusts the token's own iss to find keys: only the configured issuers'.
func (t *IDTokens) Check(ctx context.Context, tok string) (agenttoken.CIJob, error) {
	if len(tok) > maxIDToken {
		return agenttoken.CIJob{}, ErrIDToken
	}
	parts := strings.Split(tok, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return agenttoken.CIJob{}, ErrIDToken
	}
	var head struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	var c claims
	if decodePart(parts[0], &head) != nil || decodePart(parts[1], &c) != nil {
		return agenttoken.CIJob{}, ErrIDToken
	}
	if head.Alg != "RS256" || head.Kid == "" || len(head.Kid) > 200 {
		return agenttoken.CIJob{}, ErrIDToken
	}
	issuer := ""
	for _, is := range t.Issuers {
		if c.Iss == is {
			issuer = is // the configured value, not the token's
		}
	}
	if issuer == "" {
		return agenttoken.CIJob{}, ErrIDTokenIssuer
	}
	key, err := t.key(ctx, issuer, head.Kid)
	if err != nil {
		return agenttoken.CIJob{}, err
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return agenttoken.CIJob{}, ErrIDToken
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], sig) != nil {
		return agenttoken.CIJob{}, ErrIDTokenSig
	}
	now := t.now()
	if c.Exp == 0 || !now.Before(time.Unix(c.Exp, 0)) ||
		(c.Nbf != 0 && now.Add(clockSkew).Before(time.Unix(c.Nbf, 0))) ||
		(c.Iat != 0 && now.Add(clockSkew).Before(time.Unix(c.Iat, 0))) {
		return agenttoken.CIJob{}, ErrIDTokenExpired
	}
	if !audienceIs(c.Aud, t.Audience) {
		return agenttoken.CIJob{}, ErrIDTokenAud
	}
	if c.Jti == "" || len(c.Jti) > 200 || !isNumber(c.RepoID) || !isNumber(c.OwnerID) || !isNumber(c.RunID) {
		return agenttoken.CIJob{}, ErrIDToken
	}
	job := agenttoken.CIJob{
		TokenID: issuer + "|" + c.Jti,
		Expires: time.Unix(c.Exp, 0).UTC(),
		Host:    t.Host,
		RepoID:  c.RepoID,
		OwnerID: c.OwnerID,
		RunID:   c.RunID,
	}
	// workflow_ref, not job_workflow_ref: the run's own workflow file, so a
	// reusable workflow from elsewhere can't stand in for it.
	if path, ref, ok := strings.Cut(c.WorkflowRef, "@"); ok && c.Repository != "" {
		if file, ok := strings.CutPrefix(path, c.Repository+"/.github/workflows/"); ok && file != "" && !strings.Contains(file, "/") {
			if branch, ok := strings.CutPrefix(ref, "refs/heads/"); ok && branch != "" {
				job.Workflow, job.Branch = file, branch
			}
		}
	}
	// Started by Mergepace: dispatched by the App's bot account, first
	// attempt (a re-run someone starts by hand keeps the run ID and the
	// first actor, but not the attempt number).
	if c.EventName == "workflow_dispatch" && c.RunAttempt == "1" && isNumber(c.ActorID) {
		if id, err := t.bot(ctx); err == nil && id > 0 && strconv.FormatInt(id, 10) == c.ActorID {
			job.ByMergepace = true
		} else if err != nil {
			return agenttoken.CIJob{}, err
		}
	}
	return job, nil
}

// Repo reads repository name's current ID, owner ID and default branch
// from GitHub.
func (t *IDTokens) Repo(ctx context.Context, name string) (agenttoken.CIRepo, error) {
	owner, repo, _ := strings.Cut(name, "/")
	if !ValidRepo(owner, repo) {
		return agenttoken.CIRepo{}, errRepoGone
	}
	var r struct {
		ID            int64  `json:"id"`
		DefaultBranch string `json:"default_branch"`
		Owner         struct {
			ID int64 `json:"id"`
		} `json:"owner"`
	}
	if err := t.GitHub.get(ctx, repoPath(owner, repo), &r); err != nil {
		var ge *Error
		if errors.As(err, &ge) && ge.Status == 404 {
			return agenttoken.CIRepo{}, errRepoGone
		}
		return agenttoken.CIRepo{}, err
	}
	if r.ID <= 0 || r.Owner.ID <= 0 || r.DefaultBranch == "" {
		return agenttoken.CIRepo{}, errors.New("github: the repository's ID, owner or default branch was missing from GitHub's answer; try again later")
	}
	return agenttoken.CIRepo{Host: t.Host, ID: strconv.FormatInt(r.ID, 10), OwnerID: strconv.FormatInt(r.Owner.ID, 10),
		DefaultBranch: r.DefaultBranch}, nil
}

// maxBotMiss bounds IDTokens.botMiss.
const maxBotMiss = 10

// rememberBotMissLocked records that GitHub gave no account for login at
// now. When botMiss is full, the oldest miss is forgotten to make room, so
// the others stay kept.
func (t *IDTokens) rememberBotMissLocked(login string, now time.Time) {
	if t.botMiss == nil {
		t.botMiss = map[string]time.Time{}
	}
	if _, ok := t.botMiss[login]; !ok && len(t.botMiss) >= maxBotMiss {
		oldest, first := "", true
		for l, at := range t.botMiss {
			if first || at.Before(t.botMiss[oldest]) || (at.Equal(t.botMiss[oldest]) && l < oldest) {
				oldest, first = l, false
			}
		}
		delete(t.botMiss, oldest)
	}
	t.botMiss[login] = now
}

// bot returns the App's bot account ID, read once from GitHub (an account
// ID never changes). 0 when the bot's login isn't known.
func (t *IDTokens) bot(ctx context.Context) (int64, error) {
	if t.BotLogin == nil || t.GitHub == nil {
		return 0, nil
	}
	login := t.BotLogin(ctx)
	if login == "" {
		return 0, nil
	}
	now := t.now()
	t.mu.Lock()
	id, ok := t.botID[login]
	missed, miss := t.botMiss[login]
	t.mu.Unlock()
	if ok {
		return id, nil
	}
	if miss && now.Sub(missed) < BotMissFor && !now.Before(missed) {
		return 0, nil
	}
	var u struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
	}
	if err := t.GitHub.get(ctx, "/users/"+url.PathEscape(login), &u); err != nil {
		return 0, errBotUnreadable
	}
	if u.ID <= 0 || !strings.EqualFold(u.Login, login) {
		t.mu.Lock()
		t.rememberBotMissLocked(login, now)
		t.mu.Unlock()
		return 0, nil
	}
	t.mu.Lock()
	delete(t.botMiss, login)
	if t.botID == nil {
		t.botID = map[string]int64{}
	}
	if len(t.botID) < 10 {
		t.botID[login] = u.ID
	}
	t.mu.Unlock()
	return u.ID, nil
}

// key returns issuer's key kid, reading the issuer's keys when they are
// old, or when kid is new and they weren't read in the last
// KeysRefreshEvery. While the issuer can't be read, the keys last read are
// used, but never once they are KeysMaxAge old.
func (t *IDTokens) key(ctx context.Context, issuer, kid string) (*rsa.PublicKey, error) {
	if k, fresh := t.cached(issuer, kid); k != nil && fresh {
		return k, nil
	}
	t.fetch.Lock()
	defer t.fetch.Unlock()
	// Another call may have read them while this one waited.
	k, fresh := t.cached(issuer, kid)
	if k != nil && fresh {
		return k, nil
	}
	now := t.now()
	t.mu.Lock()
	ik := t.keys[issuer]
	recent := ik != nil && now.Sub(ik.read) < KeysRefreshEvery
	t.mu.Unlock()
	if recent {
		// Read less than a minute ago: an unknown key ID waits (old keys,
		// when still there, are used while they can't be read again).
		if k != nil {
			return k, nil
		}
		if ik.ok {
			return nil, ErrIDTokenKey
		}
		return nil, ErrKeysUnreadable
	}
	keys, err := t.readKeys(ctx, issuer)
	t.mu.Lock()
	if t.keys == nil {
		t.keys = map[string]*issuerKeys{}
	}
	if err != nil {
		if ik == nil {
			ik = &issuerKeys{}
			t.keys[issuer] = ik
		}
		ik.read, ik.ok = now, false
		if now.Sub(ik.good) >= KeysMaxAge {
			ik.byID = nil // too old to trust while the issuer is unreachable
		}
	} else {
		ik = &issuerKeys{byID: keys, read: now, ok: true, good: now}
		t.keys[issuer] = ik
	}
	got := ik.byID[kid]
	t.mu.Unlock()
	switch {
	case got != nil:
		return got, nil
	case err != nil:
		return nil, ErrKeysUnreadable
	}
	return nil, ErrIDTokenKey
}

// cached is issuer's key kid as last read, and whether those keys are
// younger than KeysKeepFor.
func (t *IDTokens) cached(issuer, kid string) (*rsa.PublicKey, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	ik := t.keys[issuer]
	if ik == nil {
		return nil, false
	}
	now := t.now()
	if now.Sub(ik.good) >= KeysMaxAge {
		return nil, false // last read successfully too long ago
	}
	return ik.byID[kid], ik.ok && now.Sub(ik.read) < KeysKeepFor
}

// readKeys reads issuer's published keys (its JWKS) through the shared
// client. Only RSA keys are kept, at most maxIssuerKeys.
func (t *IDTokens) readKeys(ctx context.Context, issuer string) (map[string]*rsa.PublicKey, error) {
	var set struct {
		Keys []struct {
			Kty string `json:"kty"`
			Kid string `json:"kid"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if _, err := t.HTTP.JSON(ctx, integration.Request{URL: issuer + "/.well-known/jwks"}, nil, &set); err != nil {
		return nil, err
	}
	out := map[string]*rsa.PublicKey{}
	for _, k := range set.Keys {
		if len(out) >= maxIssuerKeys {
			break
		}
		if k.Kty != "RSA" || k.Kid == "" {
			continue
		}
		n, err1 := base64.RawURLEncoding.DecodeString(k.N)
		e, err2 := base64.RawURLEncoding.DecodeString(k.E)
		if err1 != nil || err2 != nil || len(n) < 256 || len(e) == 0 || len(e) > 4 {
			continue // under 2048 bits, or not a key
		}
		exp := int(new(big.Int).SetBytes(e).Int64())
		if exp < 3 || exp%2 == 0 {
			continue
		}
		out[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: exp}
	}
	if len(out) == 0 {
		return nil, errors.New("the issuer publishes no usable keys")
	}
	return out, nil
}

func decodePart(part string, out any) error {
	b, err := base64.RawURLEncoding.DecodeString(part)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}

// audienceIs reports whether aud (a string or a list of strings) names
// want, ignoring a trailing slash. An empty want matches nothing.
func audienceIs(aud json.RawMessage, want string) bool {
	want = strings.TrimRight(want, "/")
	if want == "" {
		return false
	}
	var one string
	if json.Unmarshal(aud, &one) == nil {
		return strings.TrimRight(one, "/") == want
	}
	var many []string
	if json.Unmarshal(aud, &many) != nil {
		return false
	}
	for _, a := range many {
		if strings.TrimRight(a, "/") == want {
			return true
		}
	}
	return false
}

func isNumber(s string) bool {
	if s == "" || len(s) > 20 {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
