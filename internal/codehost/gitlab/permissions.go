package gitlab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mergepace/mergepace/internal/codehost"
)

// This file is what Setup and the pickers ask about optional permissions
// (codehost.Permissions). GitLab has no permission a person accepts later:
// connecting already asks for every scope Mergepace uses (docs/design/hosts,
// "Connecting a host"). So there is nothing to ask, and what a repository
// allows is what the connection can do there: its token's scope and its
// access level on the repository.

var (
	_ codehost.Permissions = (*Adapter)(nil)
	_ codehost.Rechecker   = (*Adapter)(nil)
)

// How long a repository's answer is kept, and for how many repositories at
// most. A person coming back to Setup reads it fresh through Recheck.
const (
	accessTTL = 5 * time.Minute
	accessMax = 512
)

// errAccessHidden is the answer for a repository the connection can't see.
var errAccessHidden = fmt.Errorf("GitLab doesn't show this repository to Mergepace's connection: connect the group again with an account that is Developer or more on it: %w", codehost.ErrNotFound)

// Asks is empty: on GitLab there is no permission to accept later.
func (*Adapter) Asks(context.Context) ([]codehost.Ask, error) {
	return []codehost.Ask{}, nil
}

// Access says which needs repo ("group/name", subgroups included) allows
// the connection now. Each need is allowed only when the connection's token
// has the api scope, its access level on the repository is Developer or
// more (repoRole: member or admin), the repository isn't archived, and the
// part the need uses is on: issues for labels and the status issue, CI/CD
// for starting agents in CI. Labels and the status issue also need the
// adapter to open issues on GitLab (codehost.NewIssuer, web.go). Anything it
// can't read counts as not allowed; a read that fails is an error, never
// "allowed". URL is "": there is no page to accept anything on.
func (a *Adapter) Access(ctx context.Context, repo string) (codehost.Access, error) {
	parts, ok := segments(repo)
	if !ok || len(parts) < 2 {
		return codehost.Access{}, errAccessHidden
	}
	if acc, ok := a.perms.get(repo, a.now()); ok {
		return acc, nil
	}
	var p projectAccess
	if err := a.get(ctx, "/projects/"+url.PathEscape(repo), &p); err != nil {
		if err = fail(err); errors.Is(err, codehost.ErrNotFound) {
			return codehost.Access{}, errAccessHidden
		}
		return codehost.Access{}, readFailed(err)
	}
	if p.ID <= 0 {
		return codehost.Access{}, errAccessHidden
	}
	api, err := a.apiScope(ctx)
	if err != nil {
		return codehost.Access{}, readFailed(err)
	}
	write := api && !p.Archived && p.writes()
	_, issuer := any(a).(codehost.NewIssuer)
	issues := write && issuer && on(p.IssuesAccessLevel, p.IssuesEnabled)
	acc := codehost.Access{Allowed: map[codehost.Need]bool{
		codehost.Labels:      issues,
		codehost.StatusIssue: issues,
		codehost.CIAgents:    write && on(p.BuildsAccessLevel, p.JobsEnabled),
		codehost.Workflows:   write,
	}}
	a.perms.put(repo, acc, a.now())
	return clone(acc), nil
}

// Recheck forgets what was read about repo, so the next Access reads it
// from GitLab again.
func (a *Adapter) Recheck(repo string) { a.perms.drop(repo) }

func readFailed(err error) error {
	if errors.Is(err, errToken) {
		return err
	}
	return fmt.Errorf("Mergepace couldn't read what GitLab allows on this repository; try again in a minute: %w", err)
}

// projectAccess is the part of GET /projects/:id that Access reads: the
// connection's own levels there and which parts are on.
type projectAccess struct {
	ID          int64 `json:"id"`
	Archived    bool  `json:"archived"`
	Permissions *struct {
		ProjectAccess *accessLevel `json:"project_access"`
		GroupAccess   *accessLevel `json:"group_access"`
	} `json:"permissions"`
	IssuesAccessLevel string `json:"issues_access_level"`
	IssuesEnabled     *bool  `json:"issues_enabled"`
	BuildsAccessLevel string `json:"builds_access_level"`
	JobsEnabled       *bool  `json:"jobs_enabled"`
}

type accessLevel struct {
	AccessLevel *int `json:"access_level"`
}

// writes says whether the connection's higher level there, the project's
// own or the group's, is Developer or more. A level it doesn't know, or
// none, is no write (repoRole fails closed).
func (p projectAccess) writes() bool {
	if p.Permissions == nil {
		return false
	}
	for _, l := range []*accessLevel{p.Permissions.ProjectAccess, p.Permissions.GroupAccess} {
		if l == nil || l.AccessLevel == nil {
			continue
		}
		if r := repoRole(*l.AccessLevel); r == codehost.RoleMember || r == codehost.RoleAdmin {
			return true
		}
	}
	return false
}

// on says whether a part of the project is on: its access level
// ("enabled", or "private" for members, which the connection is), or on an
// older server that doesn't say it, its enabled flag. Anything else is off.
func on(level string, enabled *bool) bool {
	switch level {
	case "enabled", "private":
		return true
	case "":
		return enabled != nil && *enabled
	}
	return false
}

// apiScope says whether the connection's token has the api scope, which
// every write needs. A personal, group or project access token says its
// scopes at /personal_access_tokens/self; an OAuth token at the server's
// /oauth/token/info. A token neither says it for counts as without it;
// a read that fails is its error.
func (a *Adapter) apiScope(ctx context.Context) (bool, error) {
	var pat struct {
		Scopes  scopes `json:"scopes"`
		Active  *bool  `json:"active"`
		Revoked bool   `json:"revoked"`
	}
	err := a.get(ctx, "/personal_access_tokens/self", &pat)
	if err == nil {
		return pat.Active != nil && *pat.Active && !pat.Revoked && pat.Scopes.has("api"), nil
	}
	if !errors.Is(fail(err), codehost.ErrNotFound) {
		return false, err
	}
	var info struct {
		Scope  scopes `json:"scope"`
		Scopes scopes `json:"scopes"`
	}
	if err := a.callURL(ctx, http.MethodGet, a.base+"/oauth/token/info", nil, &info); err != nil {
		if errors.Is(fail(err), codehost.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	return info.Scope.has("api") || info.Scopes.has("api"), nil
}

// scopes is a token's scopes, as a list or as one space-separated string.
type scopes []string

func (s *scopes) UnmarshalJSON(b []byte) error {
	var list []string
	if err := json.Unmarshal(b, &list); err == nil {
		*s = list
		return nil
	}
	var one string
	if err := json.Unmarshal(b, &one); err != nil {
		*s = nil // something else: no scopes (fail closed)
		return nil
	}
	*s = strings.Fields(one)
	return nil
}

func (s scopes) has(want string) bool { return slices.Contains(s, want) }

func (a *Adapter) now() time.Time {
	if a.http.Now != nil {
		return a.http.Now()
	}
	return time.Now()
}

// accessCache keeps each repository's Access for accessTTL, at most
// accessMax repositories: when full, the oldest goes. Its zero value is
// ready to use.
type accessCache struct {
	mu sync.Mutex
	m  map[string]accessEntry
}

type accessEntry struct {
	acc codehost.Access
	at  time.Time
}

func (c *accessCache) get(repo string, now time.Time) (codehost.Access, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[repo]
	if !ok || now.Sub(e.at) >= accessTTL || now.Before(e.at) {
		return codehost.Access{}, false
	}
	return clone(e.acc), true
}

func (c *accessCache) put(repo string, acc codehost.Access, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]accessEntry{}
	}
	if _, ok := c.m[repo]; !ok && len(c.m) >= accessMax {
		oldest, first := "", true
		for k, e := range c.m {
			if first || e.at.Before(c.m[oldest].at) {
				oldest, first = k, false
			}
		}
		delete(c.m, oldest)
	}
	c.m[repo] = accessEntry{acc: clone(acc), at: now}
}

func (c *accessCache) drop(repo string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.m, repo)
}

func (c *accessCache) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.m)
}

// clone copies acc, so no caller can change what is kept.
func clone(acc codehost.Access) codehost.Access {
	out := codehost.Access{URL: acc.URL, Allowed: make(map[codehost.Need]bool, len(acc.Allowed))}
	for k, v := range acc.Allowed {
		out.Allowed[k] = v
	}
	return out
}
