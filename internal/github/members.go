package github

import (
	"context"
	"errors"
	"net/http"
	"net/url"
)

// IsOwnerAdmin says whether the person with account ID userID and login
// administers the account ownerID: for a GitHub organization, an owner of
// it (the membership role "admin"); for a person's account, only that
// person (userID is ownerID). owner/name is one of the owner's
// repositories: its owner is the organization's login on the code host,
// and its installation token makes the read (the App's organization
// permission "Members: read"). A person's own account needs no read, so no
// permission.
//
// It says yes only when GitHub's answer is about that same person and that
// same organization: the user's account ID is userID and the
// organization's is ownerID (logins can be renamed and taken by someone
// else since). It fails closed: a membership not yet accepted, a role
// other than admin, an answer naming another account or no account, an
// organization other than ownerID, a login that can't be one, a refusal or
// a read that fails are never yes. A 403 is ErrNoMembersRead, "can't
// tell": the App's "Members: read" isn't accepted on the organization yet,
// so the caller can say how to accept it. Not being a member (404) is no,
// with no error; other failed reads return their error.
func (c *Client) IsOwnerAdmin(ctx context.Context, userID int64, login string, ownerID int64, owner, name string) (bool, error) {
	if userID <= 0 || ownerID <= 0 {
		return false, nil
	}
	if userID == ownerID {
		// The person's own account: account IDs are unique across people
		// and organizations, so no one else's ID is ownerID.
		return true, nil
	}
	// "." and ".." would change the path (see OrgRole).
	if !validName(login) || !ValidRepo(owner, name) {
		return false, nil
	}
	var out struct {
		State string `json:"state"`
		Role  string `json:"role"`
		User  struct {
			ID int64 `json:"id"`
		} `json:"user"`
		Organization struct {
			ID int64 `json:"id"`
		} `json:"organization"`
	}
	path := "/orgs/" + url.PathEscape(owner) + "/memberships/" + url.PathEscape(login)
	if err := c.getForRepo(ctx, owner, name, path, &out); err != nil {
		var ge *Error
		if errors.As(err, &ge) && ge.Status == http.StatusForbidden {
			return false, ErrNoMembersRead
		}
		if errors.As(err, &ge) && ge.Status == http.StatusNotFound {
			return false, nil
		}
		return false, err
	}
	return out.State == "active" && out.Role == OrgAdmin &&
		out.User.ID == userID && out.Organization.ID == ownerID, nil
}
