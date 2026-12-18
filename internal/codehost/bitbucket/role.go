package bitbucket

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strings"

	"github.com/mergepace/mergepace/internal/codehost"
	"github.com/mergepace/mergepace/internal/integration"
)

// uuid is a Bitbucket UUID as the API writes it, in braces.
var uuid = regexp.MustCompile(`^\{[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}\}$`)

// accountID is an Atlassian account ID: "557058:" and a UUID, or the
// older 24 hex digits.
var accountID = regexp.MustCompile(`^([0-9]{1,10}:[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}|[0-9a-fA-F]{24})$`)

// errUnreadable is an answer Mergepace can't read.
var errUnreadable = errors.New("Bitbucket answered with something Mergepace can't read; try again later")

// accountField is the field of the API's user that login is: its UUID or
// its account ID. A nickname isn't unique on Bitbucket, so it names no one
// here ("", false): its role is RoleNone.
func accountField(login string) (string, bool) {
	switch {
	case uuid.MatchString(login):
		return "uuid", true
	case accountID.MatchString(login):
		return "account_id", true
	}
	return "", false
}

type permissionJSON struct {
	Permission string `json:"permission"`
	User       struct {
		UUID      string `json:"uuid"`
		AccountID string `json:"account_id"`
	} `json:"user"`
}

// is says whether the entry is login's (the field accountField named).
func (p permissionJSON) is(field, login string) bool {
	if field == "uuid" {
		return strings.EqualFold(p.User.UUID, login)
	}
	return p.User.AccountID == login
}

// permissions reads the entries of a permissions list that are login's.
// The filter is sent to Bitbucket and checked again here, so an entry for
// someone else never counts.
func (a *Adapter) permissions(ctx context.Context, u, field, login string) ([]string, error) {
	q := url.Values{"q": {"user." + field + `="` + login + `"`}, "pagelen": {"100"}}
	first, err := a.request(ctx, u+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	page, err := integration.Pages(ctx, a.client, first, func(resp *integration.Response) ([]permissionJSON, string, error) {
		var body struct {
			Values []permissionJSON `json:"values"`
			Next   string           `json:"next"`
		}
		if err := json.Unmarshal(resp.Body, &body); err != nil {
			return nil, "", errUnreadable
		}
		return body.Values, body.Next, nil
	})
	if err != nil {
		return nil, fail(err)
	}
	if page.More {
		// Not every entry was read: one left out could be lower.
		return nil, codehost.ErrNotFound
	}
	var out []string
	for _, p := range page.Items {
		if p.is(field, login) {
			out = append(out, p.Permission)
		}
	}
	return out, nil
}

// repoRoles maps a repository permission to a role; anything else is
// unknown.
var repoRoles = map[string]codehost.Role{
	"read":  codehost.RoleViewer,
	"write": codehost.RoleMember,
	"admin": codehost.RoleAdmin,
}

// rank orders the roles, for the lowest of several answers.
var rank = map[codehost.Role]int{
	codehost.RoleNone: 0, codehost.RoleViewer: 1, codehost.RoleMember: 2, codehost.RoleAdmin: 3, codehost.RoleOwner: 4,
}

// Role is login's role in a repository read before (by Repo): its
// repository permission (read → viewer, write → member, admin → admin),
// and owner when it is also an owner or admin of the repository's
// workspace. login is the account's UUID ("{…}"), the ID a sign-in and
// every read of a person give; an account ID is still answered for.
//
// It fails closed: a repository not read before, a login that is neither,
// a permission it doesn't know, no permission listed, or anything it
// can't read is RoleNone (with the read's error, if any). When several
// entries are listed for one account, the lowest counts.
func (a *Adapter) Role(ctx context.Context, repoID, login string) (codehost.Role, error) {
	ws, ok := a.known(repoID)
	if !ok {
		return codehost.RoleNone, nil
	}
	field, ok := accountField(login)
	if !ok {
		return codehost.RoleNone, nil
	}
	perms, err := a.permissions(ctx, a.url("workspaces", ws, "permissions", "repositories", repoID), field, login)
	if err != nil {
		return codehost.RoleNone, err
	}
	if len(perms) == 0 {
		return codehost.RoleNone, nil
	}
	role := codehost.RoleOwner
	for _, p := range perms {
		r, ok := repoRoles[p]
		if !ok {
			return codehost.RoleNone, nil
		}
		if rank[r] < rank[role] {
			role = r
		}
	}
	if role != codehost.RoleAdmin {
		return role, nil
	}
	// Only an admin of the repository can be more: workspace owners and
	// admins are admins of every repository in it.
	wperms, err := a.permissions(ctx, a.url("workspaces", ws, "permissions"), field, login)
	if err != nil {
		return codehost.RoleNone, err
	}
	if len(wperms) == 0 {
		return codehost.RoleAdmin, nil
	}
	role = codehost.RoleOwner
	for _, p := range wperms {
		switch p {
		case "owner", "admin":
		case "member", "collaborator":
			role = codehost.RoleAdmin
		default:
			return codehost.RoleNone, nil
		}
	}
	return role, nil
}

// errTooMany is a list longer than Mergepace reads, where a shorter list
// could change a decision.
var errTooMany = errors.New("Bitbucket has more here than Mergepace reads, so it didn't decide from part of it")
