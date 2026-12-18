package github

import (
	"context"
	"errors"
	"net/http"
	"net/url"
)

// The roles OrgRole answers.
const (
	OrgAdmin  = "admin"
	OrgMember = "member"
	OrgNone   = "none"
)

// ErrNoMembersRead is OrgRole's error when the code host refused the
// read (403): the App's organization permission "Members: read" isn't
// accepted on the organization yet, so nobody can be told apart as its
// admin. It never makes anyone an admin.
var ErrNoMembersRead = errors.New(`github: the app's "Members: read" permission isn't accepted on the organization`)

// OrgRole says whether login is an admin of owner's organization on GitHub
// (OrgAdmin), a member (OrgMember) or neither (OrgNone), with the account
// ID GitHub's answer names (0 with OrgNone). It reads
// GET /orgs/{owner}/memberships/{login} with the token of the repository
// owner/name, one of the organization's, which needs the App's
// organization permission "Members: read". Logins can be renamed and taken
// by someone else since, so the caller compares the ID with the account it
// means.
//
// It fails closed: an invitation not yet accepted, a refusal (403, the
// permission not accepted yet: ErrNoMembersRead; 404, not a member), an
// answer it doesn't know, one with no account ID or a read that fails are
// never OrgAdmin. A failed read returns its error, and a 403
// ErrNoMembersRead, both with OrgNone, so the caller can log it or say
// what to do; not being a member returns OrgNone and no error. Being a
// repository admin doesn't count. A personal account (not an organization)
// gives OrgNone. A login that can't be one ("." or "..", a slash…) is
// never sent: OrgNone.
func (c *Client) OrgRole(ctx context.Context, owner, name, login string) (string, int64, error) {
	// "." and ".." would change the path. GitHub's own login rule
	// (letters, digits and hyphens) isn't used: managed users' logins
	// carry an underscore (octocat_acme).
	if !validName(login) {
		return OrgNone, 0, nil
	}
	var out struct {
		State string `json:"state"`
		Role  string `json:"role"`
		User  struct {
			ID int64 `json:"id"`
		} `json:"user"`
	}
	path := "/orgs/" + url.PathEscape(owner) + "/memberships/" + url.PathEscape(login)
	if err := c.getForRepo(ctx, owner, name, path, &out); err != nil {
		var ge *Error
		if errors.As(err, &ge) && ge.Status == http.StatusForbidden {
			return OrgNone, 0, ErrNoMembersRead
		}
		if errors.As(err, &ge) && ge.Status == http.StatusNotFound {
			return OrgNone, 0, nil
		}
		return OrgNone, 0, err
	}
	if out.State != "active" || out.User.ID <= 0 {
		return OrgNone, 0, nil
	}
	switch out.Role {
	case OrgAdmin:
		return OrgAdmin, out.User.ID, nil
	case OrgMember:
		return OrgMember, out.User.ID, nil
	}
	return OrgNone, 0, nil
}
