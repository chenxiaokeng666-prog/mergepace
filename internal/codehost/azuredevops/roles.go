package azuredevops

import (
	"context"
	"errors"
	"net/url"
	"strings"

	"github.com/mergepace/mergepace/internal/codehost"
)

// gitNamespace is the Git Repositories security namespace, the same ID on
// every organization and server.
const gitNamespace = "2e9eb7ed-3c0a-47d4-87c1-0ffdd275fd87"

// The Git Repositories permissions roles are read from.
const (
	permRead              = 2    // Read
	permContribute        = 4    // Contribute
	permManagePermissions = 8192 // Manage permissions
)

// The groups that make a person admin of a project's repositories, or
// owner of the organization: told apart by their domain (which project or
// organization they belong to) as well as their name, so a group someone
// made elsewhere under the same name never counts.
const (
	projectAdmins    = "Project Administrators"
	collectionAdmins = "Project Collection Administrators"
	projectDomain    = "vstfs:///Classification/TeamProject/"
	collectionDomain = "vstfs:///Framework/IdentityDomain/"
)

const (
	// chunk is how many identities one call asks about, so an address
	// stays short.
	chunk = 20
	// maxGroups bounds the groups read for one person. Someone in more
	// has no role here (fail closed).
	maxGroups = 200
)

// permRole maps the permissions a person has on a repository (allowed
// and not denied): Manage permissions is admin, Contribute is member
// (write), Read is viewer. Every level needs Read; anything else is no
// access (fail closed).
func permRole(perms int64) codehost.Role {
	if perms&permRead == 0 {
		return codehost.RoleNone
	}
	switch {
	case perms&permManagePermissions != 0:
		return codehost.RoleAdmin
	case perms&permContribute != 0:
		return codehost.RoleMember
	}
	return codehost.RoleViewer
}

// Role is login's role in the repository with stable ID repoID: admin for
// its project's Project Administrators and the organization's Project
// Collection Administrators, otherwise from its repository permissions
// (permRole), through every group login is in, where a deny in any of
// them wins. login is the account's sign-in name (on the cloud, its
// email address).
//
// Anything it can't read is RoleNone: an ID or login that isn't one, an
// account that isn't active or is a group, a repository the connection
// can't see or that is disabled, a person in more than maxGroups groups.
// A failed call is RoleNone with its error.
func (a *Adapter) Role(ctx context.Context, repoID, login string) (codehost.Role, error) {
	if !guid.MatchString(repoID) {
		return codehost.RoleNone, nil
	}
	r, err := a.repo(ctx, a.base+"/_apis/git/repositories/"+repoID)
	if err != nil {
		return none(err)
	}
	who, err := a.person(ctx, login)
	if err != nil || who == nil {
		return none(err)
	}
	perms, err := a.permissions(ctx, "repoV2/"+strings.ToLower(r.Project.ID)+"/"+strings.ToLower(r.ID), who.descriptors())
	if err != nil {
		return none(err)
	}
	if role := permRole(perms); role == codehost.RoleAdmin {
		return role, nil
	}
	orgID, err := a.organizationID(ctx)
	if err != nil {
		return none(err)
	}
	admin, err := a.inGroup(ctx, who, func(g identity) bool {
		return g.is(projectDomain+r.Project.ID, projectAdmins) || g.is(collectionDomain+orgID, collectionAdmins)
	})
	if err != nil {
		return none(err)
	}
	if admin {
		return codehost.RoleAdmin, nil
	}
	return permRole(perms), nil
}

// OwnerRole is login's role in the organization with stable ID ownerID:
// owner for its Project Collection Administrators, no access for everyone
// else. Anything it can't read is RoleNone, as for Role.
func (a *Adapter) OwnerRole(ctx context.Context, ownerID, login string) (codehost.Role, error) {
	if !guid.MatchString(ownerID) {
		return codehost.RoleNone, nil
	}
	orgID, err := a.organizationID(ctx)
	if err != nil {
		return none(err)
	}
	if !strings.EqualFold(ownerID, orgID) {
		return codehost.RoleNone, nil
	}
	who, err := a.person(ctx, login)
	if err != nil || who == nil {
		return none(err)
	}
	owner, err := a.inGroup(ctx, who, func(g identity) bool { return g.is(collectionDomain+orgID, collectionAdmins) })
	if err != nil || !owner {
		return none(err)
	}
	return codehost.RoleOwner, nil
}

// none is no access, with err unless it only says the thing isn't there
// or can't be read.
func none(err error) (codehost.Role, error) {
	if errors.Is(err, codehost.ErrNotFound) {
		err = nil
	}
	return codehost.RoleNone, err
}

type property struct {
	Value any `json:"$value"`
}

// identity is a person or a group as the identities API answers.
type identity struct {
	Descriptor  string              `json:"descriptor"`
	IsActive    bool                `json:"isActive"`
	IsContainer bool                `json:"isContainer"` // a group
	MemberOf    []string            `json:"memberOf"`
	Properties  map[string]property `json:"properties"`
}

// prop is a text property; "" when missing or not text.
func (i identity) prop(name string) string {
	s, _ := i.Properties[name].Value.(string)
	return s
}

// is says whether i is the active group name in domain.
func (i identity) is(domain, name string) bool {
	return i.IsContainer && i.IsActive && i.Descriptor != "" &&
		strings.EqualFold(i.prop("Domain"), domain) && strings.EqualFold(i.prop("Account"), name)
}

// descriptors are the person's own and every group they are in.
func (i *identity) descriptors() []string {
	return append([]string{i.Descriptor}, i.MemberOf...)
}

// person reads login's identity with every group they are in (groups of
// groups included). nil, with no error, for a login that isn't one, isn't
// found or found twice, an account that isn't active, a group, or one in
// more than maxGroups groups.
func (a *Adapter) person(ctx context.Context, login string) (*identity, error) {
	if !validLogin(login) {
		return nil, nil
	}
	q := url.Values{"searchFilter": {"General"}, "filterValue": {login}, "queryMembership": {"Expanded"}}
	var found struct {
		Value []identity `json:"value"`
	}
	if err := a.get(ctx, a.identity+"/_apis/identities", q, &found); err != nil {
		if err = fail(err); errors.Is(err, codehost.ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	var who *identity
	for i := range found.Value {
		id := &found.Value[i]
		if !strings.EqualFold(id.prop("Account"), login) {
			continue
		}
		if who != nil {
			return nil, nil // two answers
		}
		who = id
	}
	if who == nil || !who.IsActive || who.IsContainer || !validDescriptor(who.Descriptor) || len(who.MemberOf) > maxGroups {
		return nil, nil
	}
	for _, d := range who.MemberOf {
		if !validDescriptor(d) {
			return nil, nil
		}
	}
	return who, nil
}

// inGroup reads the groups who is in and says whether any matches.
func (a *Adapter) inGroup(ctx context.Context, who *identity, match func(identity) bool) (bool, error) {
	for start := 0; start < len(who.MemberOf); start += chunk {
		ds := who.MemberOf[start:min(start+chunk, len(who.MemberOf))]
		q := url.Values{"descriptors": {strings.Join(ds, ",")}, "queryMembership": {"None"}}
		var got struct {
			Value []*identity `json:"value"` // null for one it can't find
		}
		if err := a.get(ctx, a.identity+"/_apis/identities", q, &got); err != nil {
			return false, fail(err)
		}
		for _, g := range got.Value {
			if g != nil && contains(ds, g.Descriptor) && match(*g) {
				return true, nil
			}
		}
	}
	return false, nil
}

type aceJSON struct {
	Descriptor   string `json:"descriptor"`
	Allow        int64  `json:"allow"`
	Deny         int64  `json:"deny"`
	ExtendedInfo *struct {
		EffectiveAllow int64 `json:"effectiveAllow"`
		EffectiveDeny  int64 `json:"effectiveDeny"`
	} `json:"extendedInfo"`
}

// effective is the entry's allow and deny with what it inherits, when the
// answer says; its own otherwise.
func (e aceJSON) effective() (allow, deny int64) {
	if e.ExtendedInfo != nil {
		return e.ExtendedInfo.EffectiveAllow, e.ExtendedInfo.EffectiveDeny
	}
	return e.Allow, e.Deny
}

type aclJSON struct {
	Token              string             `json:"token"`
	InheritPermissions bool               `json:"inheritPermissions"`
	Aces               map[string]aceJSON `json:"acesDictionary"`
}

// permissions are the Git Repositories permissions descriptors have
// together on the repository with security token repoToken
// ("repoV2/<project>/<repository>"): for each descriptor, the
// repository's entry, and the project's for what the repository's
// doesn't set itself (when it inherits); then whatever any of them
// denies is denied, so a deny in one group wins over an allow in another.
func (a *Adapter) permissions(ctx context.Context, repoToken string, descriptors []string) (int64, error) {
	projectToken := repoToken[:strings.LastIndex(repoToken, "/")]
	var allow, deny int64
	for start := 0; start < len(descriptors); start += chunk {
		ds := descriptors[start:min(start+chunk, len(descriptors))]
		repo, inherits, err := a.acl(ctx, repoToken, ds)
		if err != nil {
			return 0, err
		}
		var project map[string]aceJSON
		if inherits {
			if project, _, err = a.acl(ctx, projectToken, ds); err != nil {
				return 0, err
			}
		}
		for _, d := range ds {
			key := strings.ToLower(d)
			r, p := repo[key], project[key]
			own := r.Allow | r.Deny // what the repository sets itself
			ra, rd := r.effective()
			pa, pd := p.effective()
			allow |= ra | (pa &^ own)
			deny |= rd | (pd &^ own)
		}
	}
	return allow &^ deny, nil
}

// acl reads the entries for descriptors on one security token, keyed by
// lower-case descriptor, and whether the token inherits from its parent.
// Only the token asked about and the descriptors asked about count.
func (a *Adapter) acl(ctx context.Context, token string, descriptors []string) (map[string]aceJSON, bool, error) {
	q := url.Values{
		"token": {token}, "descriptors": {strings.Join(descriptors, ",")},
		"includeExtendedInfo": {"true"}, "recurse": {"false"},
	}
	var got struct {
		Value []aclJSON `json:"value"`
	}
	if err := a.get(ctx, a.base+"/_apis/accesscontrollists/"+gitNamespace, q, &got); err != nil {
		return nil, false, fail(err)
	}
	out := map[string]aceJSON{}
	inherits := true // no list for the token: it inherits everything
	for _, l := range got.Value {
		if !strings.EqualFold(l.Token, token) {
			continue
		}
		inherits = l.InheritPermissions
		for _, e := range l.Aces {
			if contains(descriptors, e.Descriptor) {
				out[strings.ToLower(e.Descriptor)] = e
			}
		}
	}
	return out, inherits, nil
}

// contains says whether list holds s, whatever the case.
func contains(list []string, s string) bool {
	for _, x := range list {
		if strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}

// validLogin says whether login can be an Azure DevOps sign-in name: an
// email address or DOMAIN\name, at most 256 characters, no spaces, commas
// or control characters.
func validLogin(login string) bool {
	if login == "" || len(login) > 256 {
		return false
	}
	for _, r := range login {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			strings.ContainsRune("@._-+'\\", r):
		default:
			return false
		}
	}
	return true
}

// validDescriptor says whether d can be an identity descriptor
// ("Type;identifier"), safe to join with commas into one address.
func validDescriptor(d string) bool {
	if d == "" || len(d) > 512 || !strings.Contains(d, ";") {
		return false
	}
	return !strings.ContainsFunc(d, func(r rune) bool { return r == ',' || r <= ' ' || r == 0x7f })
}
