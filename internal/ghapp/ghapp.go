// Package ghapp lets Mergepace act as a GitHub App: it signs app tokens,
// finds the installation for a repository, mints short-lived installation
// tokens (cached until shortly before they expire), and checks webhook
// signatures.
//
// A token for a repository's work is minted for that one repository
// (RepoToken), so a token used against the wrong repository, or leaked,
// reaches nothing else; only the listing of installed repositories uses an
// installation-wide token.
//
// Each repository is read with its own installation's token, so one hosted
// Mergepace serves many organisations without a shared personal token.
package ghapp

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"github.com/mergepace/mergepace/internal/listcache"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mergepace/mergepace/internal/github"
)

// ErrNotInstalled means the app isn't installed on the repository.
var ErrNotInstalled = errors.New("the Mergepace GitHub App isn't installed on this repository: install it there, then try again")

// App is a GitHub App identity.
type App struct {
	ID      int64
	Key     *rsa.PrivateKey
	BaseURL string
	HTTP    *http.Client
	Now     func() time.Time
	// Limits, when set, is the git host client whose limit state, reserve
	// and call counts every call this App makes goes through (#590): calls
	// with an installation token count against that installation, calls
	// with the App's JWT against the App's own budget. Nil: not counted
	// (the server always sets it; tests and tools that use an App on its
	// own leave it out). Either way a call reads its answer the same way.
	Limits *github.Client

	mu       sync.Mutex
	tokens   *listcache.LRU[tokenKey, token] // see tokenKey; made by tokenCache
	minting  map[tokenKey]chan struct{}      // closed when that key's mint ends
	installs *listcache.LRU[string, install] // "owner/name" (lower case) → installation; made by installCache
	epoch    uint64                          // bumped by Forget, ForgetRepo and Recheck, so a lookup or mint in flight can't undo them
	repoList *listcache.Cache                // every installed repository
	slug     string                          // the app's URL name, read once (see Slug)
	slugFail time.Time                       // when the last read of it failed (see Slug)
	perms    map[string]string               // the permissions the app asks for (see Permissions)
	permsAt  time.Time                       // when perms was read, or its read last failed
	permsErr error                           // the last read's error, kept with permsAt
	agentTok map[tokenKey]token              // agents' narrowed tokens (agenttoken.go), never the server's own

	// tokenStep, set only by tests, is called in token at "miss" (the
	// cache had no usable token, before the lock is taken again) and at
	// "wait" (about to wait for another caller's mint of the same key).
	tokenStep func(step string)
}

// tokenKey names a cached token: an installation's token for one
// repository ("owner/name", lower case), or its installation-wide one (repo
// "", used only to list the installation's repositories).
type tokenKey struct {
	id   int64
	repo string
}

// tokenCache returns the token cache, making it on first use. When full it
// drops the least recently used token of the installation holding the most,
// never empties itself (#5585). a.mu must be held.
func (a *App) tokenCache() *listcache.LRU[tokenKey, token] {
	if a.tokens == nil {
		a.tokens = listcache.NewLRU[tokenKey, token](maxTokens, maxTokens, func(k tokenKey) string {
			return strconv.FormatInt(k.id, 10)
		})
	}
	return a.tokens
}

// installCache returns the installation lookups, making them on first use.
// When full the least recently used lookup goes, never all of them (#5585).
// Each key is its own installation's lookup, so one group (nil) gives the
// same order as a group per key without scanning every group to evict.
// a.mu must be held.
func (a *App) installCache() *listcache.LRU[string, install] {
	if a.installs == nil {
		a.installs = listcache.NewLRU[string, install](maxInstalls, maxInstalls, nil)
	}
	return a.installs
}

type token struct {
	value   string
	expires time.Time
}

type install struct {
	id      int64 // 0: not installed
	checked time.Time
	perms   map[string]string // what the installation may do, e.g. "issues" → "write"
	url     string            // the installation's settings page on GitHub
}

// Access is what the app's installation on one repository may do, and
// where on GitHub a person changes it.
type Access struct {
	ID int64
	// Permissions are the installation's accepted permissions, e.g.
	// "issues" → "write". A permission it doesn't have is missing.
	Permissions map[string]string
	// URL is the installation's settings page on GitHub, where pending
	// permission requests are accepted; "" when GitHub gave none that is
	// safe to link to.
	URL string
}

// Allows says whether the permission key (e.g. "issues") is at least
// write.
func (a Access) Allows(key string) bool {
	return Writes(a.Permissions[key])
}

// Writes says whether a permission level from GitHub allows writing.
func Writes(level string) bool { return level == "write" || level == "admin" }

// How long installation lookups are reused.
const (
	installTTL    = 10 * time.Minute
	notInstallTTL = time.Minute
	tokenMargin   = 5 * time.Minute // refresh a token this long before it expires
	maxInstalls   = 10000           // lookups remembered
	maxTokens     = 10000           // tokens remembered
)

// FromEnv builds the app from MERGEPACE_APP_ID and MERGEPACE_APP_PRIVATE_KEY
// (the PEM text) or MERGEPACE_APP_PRIVATE_KEY_FILE. It returns nil, nil when
// no app is configured.
func FromEnv() (*App, error) {
	idText := os.Getenv("MERGEPACE_APP_ID")
	if idText == "" {
		return nil, nil
	}
	id, err := strconv.ParseInt(idText, 10, 64)
	if err != nil || id <= 0 {
		return nil, errors.New("MERGEPACE_APP_ID must be the app's numeric ID")
	}
	keyPEM := []byte(os.Getenv("MERGEPACE_APP_PRIVATE_KEY"))
	if len(keyPEM) == 0 {
		f := os.Getenv("MERGEPACE_APP_PRIVATE_KEY_FILE")
		if f == "" {
			return nil, errors.New("set MERGEPACE_APP_PRIVATE_KEY or MERGEPACE_APP_PRIVATE_KEY_FILE")
		}
		if keyPEM, err = os.ReadFile(f); err != nil {
			return nil, fmt.Errorf("reading the app's private key: %w", err)
		}
	}
	key, err := ParseKey(keyPEM)
	if err != nil {
		return nil, err
	}
	base := os.Getenv("GITHUB_API_URL")
	if base == "" {
		base = "https://api.github.com"
	}
	return New(id, key, base), nil
}

// New returns an app with the given ID, key and API base URL.
func New(id int64, key *rsa.PrivateKey, baseURL string) *App {
	return &App{ID: id, Key: key, BaseURL: strings.TrimRight(baseURL, "/"),
		HTTP: &http.Client{Timeout: 30 * time.Second}, Now: time.Now}
}

// ParseKey reads an RSA private key in PKCS#1 ("RSA PRIVATE KEY", what
// GitHub hands out) or PKCS#8 PEM form.
func ParseKey(pemText []byte) (*rsa.PrivateKey, error) {
	// Hosting platforms often keep a pasted key's line breaks as "\n".
	if !bytes.Contains(pemText, []byte("\n")) && bytes.Contains(pemText, []byte(`\n`)) {
		pemText = bytes.ReplaceAll(pemText, []byte(`\n`), []byte("\n"))
	}
	block, _ := pem.Decode(pemText)
	if block == nil {
		return nil, errors.New("the app's private key isn't PEM text; put the downloaded .pem file in MERGEPACE_APP_PRIVATE_KEY_FILE")
	}
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return k, nil
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("couldn't read the app's private key (it must be the unencrypted RSA key GitHub gives you); put the .pem file in MERGEPACE_APP_PRIVATE_KEY_FILE")
	}
	rk, ok := k.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("the app's private key isn't an RSA key")
	}
	return rk, nil
}

// JWT returns a token that authenticates as the app itself, valid for nine
// minutes (GitHub allows ten) and backdated a minute for clock drift.
func (a *App) JWT() (string, error) {
	now := a.Now()
	enc := base64.RawURLEncoding
	header := enc.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims, err := json.Marshal(map[string]any{
		"iat": now.Add(-time.Minute).Unix(),
		"exp": now.Add(9 * time.Minute).Unix(),
		"iss": strconv.FormatInt(a.ID, 10),
	})
	if err != nil {
		return "", err
	}
	signing := header + "." + enc.EncodeToString(claims)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, a.Key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return signing + "." + enc.EncodeToString(sig), nil
}

// RepoToken returns an installation token for owner/name alone: it is
// minted for that one repository, with the permissions the installation
// has, and reaches no other repository. It fits github.Client.RepoToken.
func (a *App) RepoToken(ctx context.Context, owner, name string) (string, error) {
	id, err := a.Installation(ctx, owner, name)
	if err != nil {
		return "", err
	}
	key := tokenKey{id: id, repo: strings.ToLower(owner + "/" + name)}
	tok, err := a.token(ctx, key, name)
	var se *statusError
	if errors.As(err, &se) && (se.status == http.StatusNotFound || se.status == http.StatusUnprocessableEntity || notReached403(se)) {
		if se.status == http.StatusNotFound {
			// The installation is gone (uninstalled, perhaps reinstalled
			// with a new ID) and no webhook told us.
			a.Forget(id)
		} else {
			// The installation no longer reaches this repository.
			a.ForgetRepo(owner, name)
		}
		// Look it up again, once.
		if id, err = a.Installation(ctx, owner, name); err != nil {
			return "", err
		}
		key.id = id
		return a.token(ctx, key, name)
	}
	return tok, err
}

// notReached403 says whether a 403 to a token request for one repository
// means the installation doesn't reach it: GitHub documents 403 for that
// call, and a server (GitHub Enterprise Server among them) may answer it
// where github.com answers 422 (#1819). It is then handled as 422: the
// lookup is done again once, and no token is made if it still fails (never
// an installation-wide one instead). A 403 for a rate limit isn't one: it
// is returned as it is, with no second call.
func notReached403(se *statusError) bool {
	return se.status == http.StatusForbidden && !strings.Contains(strings.ToLower(se.msg), "rate limit")
}

// Installation returns the installation ID of the app on owner/name.
func (a *App) Installation(ctx context.Context, owner, name string) (int64, error) {
	in, err := a.lookup(ctx, owner, name)
	return in.id, err
}

// Access returns what the app's installation on owner/name may do. It is
// read with the installation lookup and reused as long (ten minutes, or
// until GitHub sends an installation event, such as new permissions
// accepted).
func (a *App) Access(ctx context.Context, owner, name string) (Access, error) {
	in, err := a.lookup(ctx, owner, name)
	if err != nil {
		return Access{}, err
	}
	perms := make(map[string]string, len(in.perms))
	for k, v := range in.perms {
		perms[k] = v
	}
	return Access{ID: in.id, Permissions: perms, URL: in.url}, nil
}

// lookup finds the installation on owner/name, from the cache when fresh.
func (a *App) lookup(ctx context.Context, owner, name string) (install, error) {
	key := strings.ToLower(owner + "/" + name)
	now := a.Now()
	a.mu.Lock()
	epoch := a.epoch
	if in, ok := a.installCache().Get(key); ok {
		ttl := installTTL
		if in.id == 0 {
			ttl = notInstallTTL
		}
		if now.Sub(in.checked) < ttl {
			a.mu.Unlock()
			if in.id == 0 {
				return install{}, ErrNotInstalled
			}
			return in, nil
		}
	}
	a.mu.Unlock()

	var out struct {
		ID          int64             `json:"id"`
		Permissions map[string]string `json:"permissions"`
		HTMLURL     string            `json:"html_url"`
	}
	path := "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(name) + "/installation"
	status, err := a.call(ctx, http.MethodGet, path, &out)
	if status == http.StatusNotFound {
		a.remember(key, install{checked: now}, epoch)
		return install{}, ErrNotInstalled
	}
	if err != nil {
		return install{}, err
	}
	in := install{id: out.ID, checked: now, perms: keepPerms(out.Permissions), url: safeLink(out.HTMLURL)}
	a.remember(key, in, epoch)
	return in, nil
}

// maxPerms caps the permissions kept per installation or app (GitHub has
// about thirty).
const maxPerms = 64

// keepPerms keeps at most maxPerms short permission entries.
func keepPerms(in map[string]string) map[string]string {
	out := make(map[string]string, min(len(in), maxPerms))
	for k, v := range in {
		if len(out) >= maxPerms {
			break
		}
		if len(k) <= 64 && len(v) <= 16 {
			out[k] = v
		}
	}
	return out
}

// WebBase is the address of the host's web pages, without a closing
// slash: https://github.com for the public API, and for a GitHub
// Enterprise Server API (https://ghe.example.com/api/v3) its own
// address. "" when BaseURL can't be read.
func (a *App) WebBase() string {
	u, err := url.Parse(strings.TrimSpace(a.BaseURL))
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return ""
	}
	if strings.EqualFold(u.Hostname(), "api.github.com") {
		return "https://github.com"
	}
	return u.Scheme + "://" + u.Host
}

// safeLink keeps u only when it is a plain https address, so a page can
// link to it.
func safeLink(u string) string {
	p, err := url.Parse(u)
	if err != nil || p.Scheme != "https" || p.Host == "" || p.User != nil || len(u) > 500 {
		return ""
	}
	return p.String()
}

// remember caches a lookup, unless Forget ran while it was in flight.
func (a *App) remember(key string, in install, epoch uint64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.epoch != epoch {
		return
	}
	a.installCache().Put(key, in)
}

// InstallationToken returns an installation-wide token for installation
// id, reusing a cached one until five minutes before it expires. It reaches
// every repository of the installation, so it is used only to list them
// (InstalledRepos); a repository's work uses RepoToken.
func (a *App) InstallationToken(ctx context.Context, id int64) (string, error) {
	return a.token(ctx, tokenKey{id: id}, "")
}

// token returns the token for key, reusing a cached one until five minutes
// before it expires. name is the repository's name as GitHub knows it ("" for
// an installation-wide token). Concurrent callers for the same key share one
// request; other keys are not held up.
func (a *App) token(ctx context.Context, key tokenKey, name string) (string, error) {
	for {
		if t, ok := a.cachedToken(key); ok {
			return t, nil
		}
		a.step("miss")
		a.mu.Lock()
		// Look again under the lock: a mint that finished since the look
		// above has kept a fresh token, so use it rather than mint another.
		if t, ok := a.cachedTokenLocked(key); ok {
			a.mu.Unlock()
			return t, nil
		}
		if a.minting == nil {
			a.minting = map[tokenKey]chan struct{}{}
		}
		wait, busy := a.minting[key]
		if !busy {
			done := make(chan struct{})
			a.minting[key] = done
			epoch := a.epoch
			a.mu.Unlock()
			tok, err := a.mintToken(ctx, key, name, epoch)
			a.mu.Lock()
			delete(a.minting, key)
			a.mu.Unlock()
			close(done)
			return tok, err
		}
		a.mu.Unlock()
		a.step("wait")
		select {
		case <-wait: // try the cache again; mint ourselves if that one failed
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}

// mintToken asks GitHub for key's token: for one repository when key.repo is
// set, installation-wide otherwise. It is cached unless Forget, ForgetRepo or
// Recheck ran while it was in flight.
func (a *App) mintToken(ctx context.Context, key tokenKey, name string, epoch uint64) (string, error) {
	var body []byte
	if key.repo != "" {
		b, err := json.Marshal(map[string][]string{"repositories": {name}})
		if err != nil {
			return "", err
		}
		body = b
	}
	var out struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if _, err := a.callBody(ctx, http.MethodPost, fmt.Sprintf("/app/installations/%d/access_tokens", key.id), body, &out); err != nil {
		return "", err
	}
	if out.Token == "" {
		return "", errors.New("github: no installation token in the reply")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.epoch != epoch {
		return out.Token, nil
	}
	tokens := a.tokenCache()
	if _, ok := tokens.Get(key); !ok && tokens.Len() >= maxTokens {
		// Full: drop the expired ones first; the cache then evicts the
		// least recently used token of the fullest installation, if needed.
		now := a.Now()
		var expired []tokenKey
		tokens.Range(func(k tokenKey, t token) bool {
			if !now.Before(t.expires) {
				expired = append(expired, k)
			}
			return true
		})
		for _, k := range expired {
			tokens.Delete(k)
		}
	}
	tokens.Put(key, token{value: out.Token, expires: out.ExpiresAt})
	return out.Token, nil
}

// step calls the test hook tokenStep, if set.
func (a *App) step(name string) {
	if a.tokenStep != nil {
		a.tokenStep(name)
	}
}

func (a *App) cachedToken(key tokenKey) (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cachedTokenLocked(key)
}

// cachedTokenLocked is cachedToken for a caller that holds a.mu.
func (a *App) cachedTokenLocked(key tokenKey) (string, bool) {
	if t, ok := a.tokenCache().Get(key); ok && a.Now().Add(tokenMargin).Before(t.expires) {
		return t.value, true
	}
	return "", false
}

// InstalledRepos lists every repository the app is installed on, sorted,
// reused for five minutes, one listing at a time. Used where nobody signs in
// (the web password mode, the MCP connector's repository list).
func (a *App) InstalledRepos(ctx context.Context) ([]string, error) {
	a.mu.Lock()
	if a.repoList == nil {
		a.repoList = &listcache.Cache{TTL: 5 * time.Minute, FailTTL: time.Minute, Timeout: time.Minute, Now: a.Now}
	}
	c := a.repoList
	a.mu.Unlock()
	return c.Get(ctx, a.listInstalled)
}

// slugFailTTL is how long a failed read of the slug is remembered.
const slugFailTTL = time.Minute

// Slug returns the app's URL name (github.com/apps/<slug>), read once from
// GET /app as the app and kept. It is "" when GitHub can't be asked; a
// failed read is remembered for a minute (so a page render doesn't wait on
// GitHub each time), then the next call tries again.
func (a *App) Slug(ctx context.Context) string {
	a.mu.Lock()
	s, failed := a.slug, a.slugFail
	a.mu.Unlock()
	if s != "" {
		return s
	}
	if !failed.IsZero() && a.Now().Sub(failed) < slugFailTTL {
		return ""
	}
	var out struct {
		Slug string `json:"slug"`
	}
	_, err := a.call(ctx, http.MethodGet, "/app", &out)
	ok := err == nil && out.Slug != ""
	// The slug goes into a link: keep only what GitHub allows in one.
	for _, c := range out.Slug {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			ok = false
		}
	}
	if !ok {
		a.mu.Lock()
		a.slugFail = a.Now()
		a.mu.Unlock()
		return ""
	}
	a.mu.Lock()
	a.slug = out.Slug
	a.mu.Unlock()
	return out.Slug
}

// permsTTL is how long the app's own permissions are reused (its owner
// may change them on GitHub at any time).
const permsTTL = 10 * time.Minute

// Permissions returns the permissions the app asks for (its settings on
// GitHub, read from GET /app as the app), e.g. "issues" → "write": an
// installation can accept only these. Reused for ten minutes; a failed read
// is remembered for a minute.
func (a *App) Permissions(ctx context.Context) (map[string]string, error) {
	now := a.Now()
	a.mu.Lock()
	perms, at, failed := a.perms, a.permsAt, a.permsErr
	a.mu.Unlock()
	switch {
	case failed != nil && now.Sub(at) < slugFailTTL:
		return nil, failed
	case failed == nil && perms != nil && now.Sub(at) < permsTTL:
		return clonePerms(perms), nil
	}
	var out struct {
		Permissions map[string]string `json:"permissions"`
	}
	_, err := a.call(ctx, http.MethodGet, "/app", &out)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.permsAt = now
	if err != nil {
		a.permsErr = err
		return nil, err
	}
	a.perms, a.permsErr = keepPerms(out.Permissions), nil
	return clonePerms(a.perms), nil
}

func clonePerms(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (a *App) listInstalled(ctx context.Context) ([]string, error) {
	var insts []struct {
		ID      int64 `json:"id"`
		Account struct {
			Login string `json:"login"`
		} `json:"account"`
	}
	if _, err := a.call(ctx, http.MethodGet, "/app/installations?per_page=100", &insts); err != nil {
		return nil, err
	}
	if len(insts) > 20 {
		insts = insts[:20]
	}
	repos := []string{}
	for _, in := range insts {
		// Calls are counted per account; an installation whose account has
		// no login is counted under its ID ("#" is never in a login).
		owner := in.Account.Login
		if owner == "" {
			owner = fmt.Sprintf("#%d", in.ID)
		}
		tok, err := a.InstallationToken(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		for page := 1; page <= 30; page++ { // up to 3,000 per installation
			var batch struct {
				Repositories []struct {
					FullName string `json:"full_name"`
				} `json:"repositories"`
			}
			if err := a.getAs(ctx, owner, tok, fmt.Sprintf("/installation/repositories?per_page=100&page=%d", page), &batch); err != nil {
				return nil, err
			}
			for _, r := range batch.Repositories {
				repos = append(repos, r.FullName)
			}
			if len(batch.Repositories) < 100 {
				break
			}
		}
	}
	sort.Slice(repos, func(i, j int) bool { return strings.ToLower(repos[i]) < strings.ToLower(repos[j]) })
	return repos, nil
}

// getAs reads path with the installation token of owner's installation.
func (a *App) getAs(ctx context.Context, owner, tok, path string, out any) error {
	if a.Limits != nil {
		release, err := a.Limits.InstallationGate(ctx, owner)
		if err != nil {
			return err
		}
		defer release()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.BaseURL+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "mergepace")
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := a.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if a.Limits != nil {
		if err := a.Limits.InstallationDone(ctx, owner, resp, b); err != nil {
			return err
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return &statusError{status: resp.StatusCode, msg: fmt.Sprintf("github: GET %s returned %d", path, resp.StatusCode)}
	}
	return json.Unmarshal(b, out)
}

// Forget drops everything cached for an installation (after it is removed,
// suspended or its repositories change).
func (a *App) Forget(id int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.epoch++
	if a.repoList != nil {
		a.repoList.Reset()
	}
	a.tokenCache().DeleteFunc(func(k tokenKey) bool { return k.id == id })
	installs := a.installCache()
	var gone []string
	installs.Range(func(k string, in install) bool {
		if in.id == id {
			gone = append(gone, k)
		}
		return true
	})
	for _, k := range gone {
		installs.Delete(k)
	}
}

// ForgetRepo drops the cached installation lookup and token for one
// repository, so a new installation is noticed at once.
func (a *App) ForgetRepo(owner, name string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.epoch++
	if a.repoList != nil {
		a.repoList.Reset()
	}
	key := strings.ToLower(owner + "/" + name)
	a.installCache().Delete(key)
	a.dropRepoTokens(key)
}

// dropRepoTokens drops repo's tokens (key "owner/name", lower case) from
// every installation. a.mu must be held.
func (a *App) dropRepoTokens(repo string) {
	a.tokenCache().DeleteFunc(func(k tokenKey) bool { return k.repo == repo })
}

// Recheck drops what is cached about owner/name's installation, its
// permissions and its token included, so the next call reads them from
// GitHub again: a person who just accepted new permissions sees them at
// once, without waiting for the installation event or the cache to expire
// (a token made before keeps the old permissions until it expires).
func (a *App) Recheck(owner, name string) {
	key := strings.ToLower(owner + "/" + name)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.epoch++
	a.dropRepoTokens(key)
	a.installCache().Delete(key)
}

// call sends an app-authenticated request and decodes the JSON reply.
func (a *App) call(ctx context.Context, method, path string, out any) (int, error) {
	return a.callBody(ctx, method, path, nil, out)
}

// callBody is call with a JSON request body (none when body is nil).
func (a *App) callBody(ctx context.Context, method, path string, body []byte, out any) (int, error) {
	jwt, err := a.JWT()
	if err != nil {
		return 0, err
	}
	if a.Limits != nil {
		release, err := a.Limits.AppGate(ctx)
		if err != nil {
			return 0, err
		}
		defer release()
	}
	req, err := http.NewRequestWithContext(ctx, method, a.BaseURL+path, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "mergepace")
	req.Header.Set("Authorization", "Bearer "+jwt)
	resp, err := a.HTTP.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp.StatusCode, err
	}
	if a.Limits != nil {
		if err := a.Limits.AppDone(ctx, resp, b); err != nil {
			return resp.StatusCode, err
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return resp.StatusCode, &statusError{status: resp.StatusCode,
			msg: fmt.Sprintf("github: %s %s returned %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(b[:min(len(b), 300)])))}
	}
	return resp.StatusCode, json.Unmarshal(b, out)
}

type statusError struct {
	status int
	msg    string
}

func (e *statusError) Error() string { return e.msg }
