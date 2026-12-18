// Package azuredevops is Azure DevOps Repos as a codehost.Host
// (docs/design/hosts, section 1): a client on the integrations base for one
// configured Azure DevOps organization (on the cloud, or a collection on
// Azure DevOps Server), repositories and the organization read through
// its REST API, roles mapped from a person's repository permissions and
// groups, and its service hooks (codehost.Hooker): adding them and
// checking the secret header Mergepace sets on each.
//
// The organization is the owner: a repository at "org/project/repo"
// belongs to "org". Projects only group repositories here.
//
// Part 1b of the adapter adds the reads (reads.go): pull requests and
// their files, pipeline runs, reviewer votes and comments. The write side
// starts with merge.go: completing a pull request at exactly the commit
// Mergepace decided on (CapMerge). signin.go is the sign-in with
// Microsoft Entra ID and the read of who signed in. Nothing is wired into
// the server yet.
package azuredevops

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/mergepace/mergepace/internal/codehost"
	"github.com/mergepace/mergepace/internal/integration"
	"github.com/mergepace/mergepace/internal/integration/safehttp"
)

// Name is the adapter's registered name.
const Name = "azuredevops"

// title is the host's name on screen.
const title = "Azure DevOps"

// apiVersion is the REST API version asked for: the newest that Azure
// DevOps Server 2022 answers as well as the cloud.
const apiVersion = "7.0"

// Spec describes the adapter.
func Spec() integration.Spec {
	return integration.Spec{
		Name: Name, Title: title, Area: integration.AreaCodeHost,
		Docs: "docs/hosts/azuredevops.md", HostFolder: ".azuredevops",
	}
}

// Config is one configured Azure DevOps organization.
type Config struct {
	// ID is the host's config ID: the first half of every stored key.
	ID string
	// BaseURL is the organization's web address: https://dev.azure.com/
	// and the organization's name, or a collection on Azure DevOps
	// Server, e.g. https://devops.example/tfs/DefaultCollection. Its
	// last part is the organization's name. The server's operator lists
	// it; it is never taken from a form or a payload (a configured host,
	// AGENTS.md).
	BaseURL string
	// IdentityURL is where people and groups are read: on the cloud
	// https://vssps.dev.azure.com/ and the organization's name; BaseURL
	// when empty (Azure DevOps Server answers both on one address).
	IdentityURL string
	// Token gives the token for a call: the connection's. It is sent only
	// to BaseURL and IdentityURL and never put in an error or a log line.
	Token func(ctx context.Context) (string, error)
	// PAT says Token gives a personal access token, which Azure DevOps
	// takes as Basic authentication; otherwise it is sent as a bearer
	// token (Microsoft Entra ID or OAuth).
	PAT bool
	// TLS adds to the system's TLS settings, e.g. the root certificate of
	// an Azure DevOps Server; nil for the system's.
	TLS *tls.Config
	// Health, when set, records how the server answers.
	Health *integration.Health
	// Now is the clock; time.Now when nil.
	Now func() time.Time
}

// Adapter is Azure DevOps Repos as a codehost.Host. Make one with New.
type Adapter struct {
	// It can't build a merge train's branch yet: the train stays off here.
	codehost.NoTrain

	id       string
	base     string // the organization's address, no closing slash
	identity string // where identities are read, no closing slash
	org      string // the organization's name: base's last part
	token    func(ctx context.Context) (string, error)
	pat      bool
	http     *integration.Client
	// sleep waits d or until ctx ends; tests swap it for a fake clock.
	sleep func(ctx context.Context, d time.Duration) error

	mu    sync.Mutex
	orgID string // the organization's stable ID, once read
}

var (
	_ codehost.Host   = (*Adapter)(nil)
	_ codehost.Hooker = (*Adapter)(nil)
)

// errAddress is a configured address that isn't one.
var errAddress = errors.New("the Azure DevOps address must start with https:// and end with the organization, e.g. https://dev.azure.com/your-organization: check the hosts list in the server's file")

// New makes an adapter for c.
func New(c Config) (*Adapter, error) {
	base, org, ok := address(c.BaseURL)
	if !ok {
		return nil, errAddress
	}
	identity := base
	if c.IdentityURL != "" {
		var ok bool
		if identity, _, ok = address(c.IdentityURL); !ok {
			return nil, errAddress
		}
	}
	if c.Token == nil {
		return nil, errors.New("the Azure DevOps host has no connection to call it with: connect the organization first")
	}
	return &Adapter{
		id: c.ID, base: base, identity: identity, org: org, token: c.Token, pat: c.PAT,
		sleep: wait,
		http: &integration.Client{
			Name: Name, Title: title, Health: c.Health, Now: c.Now,
			// A configured host: it may be on a private network and use
			// the environment's proxy (docs/integrations.md, "Configured
			// hosts").
			HTTP: &safehttp.Client{TLS: c.TLS, ConfiguredHost: true},
		},
	}, nil
}

// address checks a configured address: https://, a host, at least one
// path part, nothing after the path. It answers the address without a
// closing slash and its last part.
func address(raw string) (base, last string, ok bool) {
	base = strings.TrimRight(raw, "/")
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return "", "", false
	}
	parts, ok := segments(strings.TrimPrefix(u.Path, "/"))
	if !ok {
		return "", "", false
	}
	return base, parts[len(parts)-1], true
}

// Name is the registered name.
func (*Adapter) Name() string { return Name }

// Spec describes the adapter.
func (*Adapter) Spec() integration.Spec { return Spec() }

// Info is the server's configuration and Azure DevOps's words.
func (a *Adapter) Info() codehost.Info {
	return codehost.Info{
		ID: a.id, Kind: Name, BaseURL: a.base, Title: title,
		Nouns: codehost.Nouns{Change: "pull request", ChangeShort: "PR", ChangePrefix: "!", Organization: "organization", CI: "pipelines"},
	}
}

// Caps are the optional parts built so far: merging the exact commit
// (merge.go), reporting the merge check (check.go) and keeping its own
// service hooks (hooks.go, webhook.go). Each is declared once its part is
// built and tested, never before (docs/design/hosts, "never claimed until
// tested").
func (*Adapter) Caps() codehost.Caps {
	return codehost.Caps{codehost.CapMerge: true, codehost.CapCheck: true, codehost.CapWebhooks: true}
}

// errToken is what a call answers when there is no token to send. It says
// nothing of why, so no part of a token can reach it.
var errToken = errors.New("Mergepace has no working Azure DevOps connection for this: connect the organization again")

// errSignIn is an answer that isn't the API's: Azure DevOps answers a
// token it doesn't take with its sign-in page (203) rather than 401.
var errSignIn = errors.New("Azure DevOps didn't take Mergepace's connection: connect the organization again")

// get reads one address (its path already escaped; api-version is added)
// into out.
func (a *Adapter) get(ctx context.Context, u string, q url.Values, out any) error {
	_, err := a.call(ctx, http.MethodGet, u, q, nil, out)
	return err
}

// call sends one request to an address (its path already escaped;
// api-version is added), writes the answer's JSON into out, and gives the
// answer's headers. A POST is a query that changes nothing, so it may be
// sent again.
func (a *Adapter) call(ctx context.Context, method, u string, q url.Values, in, out any) (http.Header, error) {
	resp, err := a.send(ctx, method, u, q, true, in, out)
	if err != nil {
		return nil, err
	}
	return resp.Header, nil
}

// send is call with the choice of whether the request may be sent again
// (idem). On an answer that isn't 2xx it gives the answer too, for the
// caller to tell refusals apart; its body is never put in an error.
func (a *Adapter) send(ctx context.Context, method, u string, q url.Values, idem bool, in, out any) (*integration.Response, error) {
	tok, err := a.token(ctx)
	if err != nil || tok == "" {
		return nil, errToken
	}
	auth := "Bearer " + tok
	if a.pat {
		auth = "Basic " + base64.StdEncoding.EncodeToString([]byte(":"+tok))
	}
	return a.sendAs(ctx, auth, method, u, q, idem, in, out)
}

// sendAs is send with the Authorization header given: the connection's
// (send) or a signed-in person's own token (Identity).
func (a *Adapter) sendAs(ctx context.Context, auth, method, u string, q url.Values, idem bool, in, out any) (*integration.Response, error) {
	if q == nil {
		q = url.Values{}
	}
	q.Set("api-version", apiVersion)
	resp, err := a.http.JSON(ctx, integration.Request{
		Method: method, Idempotent: idem,
		URL:    u + "?" + q.Encode(),
		Header: http.Header{"Authorization": {auth}},
	}, in, out)
	var e *integration.Error
	if errors.As(err, &e) && e.Status == http.StatusNonAuthoritativeInfo {
		return nil, errSignIn // the sign-in page, which isn't JSON
	}
	if err != nil {
		return resp, err
	}
	// 200 reads and updates, 201 and 202 are what a create and a revert
	// answer; anything else isn't the API's.
	if resp.Status != http.StatusOK && resp.Status != http.StatusCreated && resp.Status != http.StatusAccepted {
		return nil, errSignIn
	}
	return resp, nil
}

// fail maps an answer the caller must tell apart: a repository or owner
// that isn't there and one the connection can't read look the same.
// Everything else passes through (the client's errors hold no secret).
func fail(err error) error {
	var e *integration.Error
	if errors.As(err, &e) && (e.Status == http.StatusNotFound || e.Status == http.StatusForbidden || e.Status == http.StatusUnauthorized) {
		return codehost.ErrNotFound
	}
	return err
}

// segments splits a path into its parts; false for anything that isn't
// plain "a/b/c" (empty parts, dot parts, control characters, "\").
func segments(path string) ([]string, bool) {
	parts := strings.Split(path, "/")
	for _, p := range parts {
		if p == "" || p == "." || p == ".." || strings.ContainsAny(p, "\\") || strings.ContainsFunc(p, isControl) {
			return nil, false
		}
	}
	return parts, true
}

func isControl(r rune) bool { return r < 0x20 || r == 0x7f }

// guid is an Azure DevOps ID as the API writes it.
var guid = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

type repoJSON struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	DefaultBranch string `json:"defaultBranch"`
	WebURL        string `json:"webUrl"`
	IsDisabled    bool   `json:"isDisabled"`
	Project       struct {
		ID         string `json:"id"`
		Name       string `json:"name"`
		Visibility string `json:"visibility"`
	} `json:"project"`
}

// repo reads a repository by its escaped address under the organization.
// A disabled repository, or an answer without IDs, isn't there.
func (a *Adapter) repo(ctx context.Context, u string) (repoJSON, error) {
	var r repoJSON
	if err := a.get(ctx, u, nil, &r); err != nil {
		return repoJSON{}, fail(err)
	}
	if !guid.MatchString(r.ID) || !guid.MatchString(r.Project.ID) || r.IsDisabled {
		return repoJSON{}, codehost.ErrNotFound
	}
	return r, nil
}

// Repo reads a repository by its path, "organization/project/repository".
// The organization must be this adapter's.
func (a *Adapter) Repo(ctx context.Context, path string) (codehost.Repo, error) {
	parts, ok := segments(path)
	if !ok || len(parts) != 3 || !strings.EqualFold(parts[0], a.org) {
		return codehost.Repo{}, codehost.ErrNotFound
	}
	r, err := a.repo(ctx, a.base+"/"+url.PathEscape(parts[1])+"/_apis/git/repositories/"+url.PathEscape(parts[2]))
	if err != nil {
		return codehost.Repo{}, err
	}
	orgID, err := a.organizationID(ctx)
	if err != nil {
		return codehost.Repo{}, err
	}
	return a.mapRepo(r, orgID, parts[1], parts[2]), nil
}

// mapRepo maps a repository's answer the way Repo does: the organization
// is the owner, and project and name fall back to the given ones when the
// answer has none. Anything but a private project reads as public (the
// stricter reading), and a link is only ever to the configured
// organization.
func (a *Adapter) mapRepo(r repoJSON, orgID, project, name string) codehost.Repo {
	if r.Project.Name != "" {
		project = r.Project.Name
	}
	if r.Name != "" {
		name = r.Name
	}
	vis := codehost.Public
	if r.Project.Visibility == "private" {
		vis = codehost.Private
	}
	web := r.WebURL
	if !strings.HasPrefix(web, a.base+"/") {
		web = a.base + "/" + url.PathEscape(project) + "/_git/" + url.PathEscape(name)
	}
	return codehost.Repo{
		ID: strings.ToLower(r.ID), OwnerID: orgID, Path: a.org + "/" + project + "/" + name,
		DefaultBranch: strings.TrimPrefix(r.DefaultBranch, "refs/heads/"), Visibility: vis, WebURL: web,
	}
}

// Owner reads the organization by its name. Only this adapter's
// organization is one; a project isn't an owner (its repositories belong
// to the organization).
func (a *Adapter) Owner(ctx context.Context, path string) (codehost.Owner, error) {
	if !strings.EqualFold(path, a.org) {
		return codehost.Owner{}, codehost.ErrNotFound
	}
	id, err := a.organizationID(ctx)
	if err != nil {
		return codehost.Owner{}, err
	}
	return codehost.Owner{ID: id, Path: a.org, Kind: codehost.OwnerGroup}, nil
}

// organizationID reads the organization's stable ID (the collection's
// instance ID), once: it never changes.
func (a *Adapter) organizationID(ctx context.Context) (string, error) {
	a.mu.Lock()
	id := a.orgID
	a.mu.Unlock()
	if id != "" {
		return id, nil
	}
	var c struct {
		InstanceID string `json:"instanceId"`
	}
	if err := a.get(ctx, a.base+"/_apis/connectionData", nil, &c); err != nil {
		return "", fail(err)
	}
	if !guid.MatchString(c.InstanceID) {
		return "", codehost.ErrNotFound
	}
	id = strings.ToLower(c.InstanceID)
	a.mu.Lock()
	a.orgID = id
	a.mu.Unlock()
	return id, nil
}

// wait sleeps d, or until ctx ends (then its error).
func wait(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
