package bitbucket

import (
	"context"
	"errors"
	"strings"

	"github.com/mergepace/mergepace/internal/codehost"
)

// This file is what Setup and the pickers ask about optional permissions
// (codehost.Permissions). Connecting already asks Bitbucket Cloud for every
// scope Mergepace uses, so there is nothing more to ask; Access says what
// the connection can do on one repository, from its own account's role
// there and the scopes its token carries (#5217).

var _ codehost.Permissions = (*Adapter)(nil)

// scopesHeader is where Bitbucket lists the scopes of the token a request
// was made with, comma-separated.
const scopesHeader = "X-OAuth-Scopes"

// implied are the scopes Bitbucket counts as included in another one, for
// the scopes Access checks.
var implied = map[string][]string{
	"pullrequest:write": {"repository:write"},
}

// scopes is the set of scopes a header value lists, with the ones they
// include. An empty or missing header is no scope at all.
func scopes(header string) map[string]bool {
	out := map[string]bool{}
	for _, s := range strings.Split(header, ",") {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		out[s] = true
		for _, more := range implied[s] {
			out[more] = true
		}
	}
	return out
}

// errCantSee is a repository the connection can't read: Mergepace can
// tell nothing about it.
var errCantSee = errors.New("Mergepace can't see this repository on Bitbucket: connect the workspace again with an account that has write access to it")

// errNoConnection is a connection whose account Bitbucket didn't name.
var errNoConnection = errors.New("Bitbucket didn't say which account Mergepace connects with: connect the workspace again")

// Asks is empty: Bitbucket Cloud has no permission a person accepts after
// connecting, and connecting already asked for every scope Mergepace uses.
func (*Adapter) Asks(context.Context) ([]codehost.Ask, error) {
	return []codehost.Ask{}, nil
}

// Access says which needs repo ("workspace/repository") allows the
// connection now. URL is "": there is no page to accept more on.
//
// With write access or more (member, admin or owner) on the repository,
// it allows Workflows when the token can write the repository and open
// pull requests, and CIAgents when it can start pipelines. Labels and
// StatusIssue are never allowed: Bitbucket Cloud's issues have no labels,
// and this adapter doesn't write issues.
//
// It fails closed: a need it can't confirm (a scope the token doesn't
// list, a role it can't read) isn't allowed, a read that fails is an error
// with nothing allowed, and a repository the connection can't see is an
// error that says to connect again.
func (a *Adapter) Access(ctx context.Context, repo string) (codehost.Access, error) {
	me, have, err := a.connection(ctx)
	if err != nil {
		return codehost.Access{}, err
	}
	r, err := a.Repo(ctx, repo)
	if errors.Is(err, codehost.ErrNotFound) {
		return codehost.Access{}, errCantSee
	}
	if err != nil {
		return codehost.Access{}, err
	}
	role, err := a.Role(ctx, r.ID, me)
	if errors.Is(err, codehost.ErrNotFound) {
		return codehost.Access{}, errCantSee
	}
	if err != nil {
		return codehost.Access{}, err
	}
	writes := rank[role] >= rank[codehost.RoleMember]
	return codehost.Access{Allowed: map[codehost.Need]bool{
		codehost.Labels:      false,
		codehost.StatusIssue: false,
		codehost.Workflows:   writes && have["repository:write"] && have["pullrequest:write"],
		codehost.CIAgents:    writes && have["pipeline:write"],
	}}, nil
}

// connection reads the connection's own account (its UUID, a login Role
// takes) and the scopes its token carries, from /2.0/user.
func (a *Adapter) connection(ctx context.Context) (string, map[string]bool, error) {
	r, err := a.request(ctx, a.url("user"))
	if err != nil {
		return "", nil, err
	}
	var u meJSON
	resp, err := a.client.JSON(ctx, r, nil, &u)
	if errors.Is(fail(err), codehost.ErrNotFound) {
		return "", nil, errNoConnection
	}
	if err != nil {
		return "", nil, err
	}
	if !uuid.MatchString(u.UUID) {
		return "", nil, errNoConnection
	}
	return u.UUID, scopes(resp.Header.Get(scopesHeader)), nil
}
