package access

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

// fakeGrants answers grants or err, and records the last call.
type fakeGrants struct {
	grants []Grant
	err    error
	calls  int
	fresh  bool
	asked  []Level
}

func (f *fakeGrants) Granted(_ context.Context, _ Who, levels []Level, fresh bool) ([]Grant, error) {
	f.calls++
	f.asked, f.fresh = levels, fresh
	return f.grants, f.err
}

// roleAt answers role at the levels it names (by kind and key) and None
// elsewhere, and records where it was asked.
type roleAt struct {
	roles map[Kind]Role
	asked []Level
}

func (r *roleAt) Role(_ context.Context, _ Who, level Level, _ bool) (Role, error) {
	r.asked = append(r.asked, level)
	return r.roles[level.Kind], nil
}

var (
	testOrg     = Org("gh:1", "acme")
	testProject = ProjectIn("p-1", "Mobile app", testOrg)
	testRepo    = Repo("acme/app").In(testProject.plain(), testOrg)
	person      = Who{Login: "ana", AccountID: 7, Via: ViaWeb}
)

// The design's table, "What each source allows": the role each action
// needs, whether a grant may give it, and whether it applies at a
// repository (grants are managed only at an organization or a project).
var designTable = []struct {
	row      string
	action   Action
	needs    Role
	byGrant  bool
	unAtRepo bool
}{
	{"see the level", See, Viewer, true, false},
	{"pause agents", Pause, Member, true, false},
	{"make a setting stricter, on every repository below", TightenSettings, Admin, true, false},
	{"add or test a connection not in use", Connect, Admin, true, false},
	{"revoke a secret", RevokeSecret, Admin, true, false},
	{"grant and remove members and viewers", GrantMembers, Admin, true, true},
	{"grant and remove admins and owners", GrantAdmins, Owner, true, true},
	{"end someone's grants", EndGrants, Owner, true, true},
	{"make a setting looser, or one with no stricter direction", EditSettings, Admin, false, false},
	{"change a connection in use", ChangeConnection, Admin, false, false},
	{"resume, take work, agent keys, approve", Work, Member, false, false},
}

// Every row of the table, for a grant holder and for a code host role, at
// a repository, a project and an organization.
func TestWhatEachSourceAllows(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, level := range []Level{testRepo, testProject, testOrg} {
		for _, row := range designTable {
			for _, role := range []Role{Viewer, Member, Admin, Owner} {
				name := fmt.Sprintf("%v, %s, %v", level.Kind, row.row, role)
				enough := role >= row.needs && !(row.unAtRepo && level.Kind == Repository)

				// A grant at the organization reaches down to every level.
				g := &fakeGrants{grants: []Grant{{Level: testOrg, Role: role}}}
				ok, why := Checker{Roles: &roleAt{}, Grants: g}.Can(ctx, person, row.action, level)
				if want := enough && row.byGrant; ok != want {
					t.Errorf("%s by grant: ok %v (%+v), want %v", name, ok, why, want)
				}
				if ok && (why.Grant != role || why.Role != role) {
					t.Errorf("%s by grant: why %+v, want the granted role counted", name, why)
				}

				// A code host role: at the repository or the
				// organization itself, at a project its organization's.
				src := &roleAt{roles: map[Kind]Role{level.codeHostLevel().Kind: role}}
				ok, why = Checker{Roles: src, Grants: &fakeGrants{}}.Can(ctx, person, row.action, level)
				if ok != enough {
					t.Errorf("%s by code host: ok %v (%+v), want %v", name, ok, why, enough)
				}
				if ok && why.Grant != None {
					t.Errorf("%s by code host: why %+v, want no grant counted", name, why)
				}
			}
		}
	}
}

// A project's code host role is its organization's (the code host has no
// projects), and the source is asked at the plain level.
func TestCodeHostRoleOfAProject(t *testing.T) {
	t.Parallel()
	src := &roleAt{roles: map[Kind]Role{Organization: Admin, Project: Owner}}
	r, err := Checker{Roles: src}.Role(context.Background(), person, testProject, true)
	if r != Admin || err != nil || len(src.asked) != 1 || !same(src.asked[0], testOrg) || src.asked[0].Within != nil {
		t.Errorf("Role at a project = %v, %v, asked %+v; want the organization's", r, err, src.asked)
	}
}

// Grants reach down: a project's grant counts at its repositories, the
// organization's at its projects and repositories; the check asks for the
// level and every level above it, fresh on writes. Grants for other levels
// don't count, nor do roles out of range.
func TestGrantsReachDown(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	g := &fakeGrants{grants: []Grant{{Level: testProject.plain(), Role: Admin}}}
	c := Checker{Roles: &roleAt{}, Grants: g}
	if ok, why := c.Can(ctx, person, TightenSettings, testRepo); !ok || why.Grant != Admin {
		t.Errorf("project admin at its repository: ok %v, why %+v", ok, why)
	}
	if !g.fresh || len(g.asked) != 2 || !same(g.asked[0], testProject) || !same(g.asked[1], testOrg) || g.asked[0].Within != nil {
		t.Errorf("grants asked for %+v, fresh %v; want the project and the organization, fresh", g.asked, g.fresh)
	}
	if ok, _ := c.Can(ctx, person, TightenSettings, testOrg); ok {
		t.Error("a project's grant counted at its organization")
	}
	if ok, _ := c.Shown(ctx, person, See, testProject); !ok || g.fresh {
		t.Errorf("see a project with its grant: ok %v, fresh %v; want true, a kept answer", ok, g.fresh)
	}
	// A repository with no levels above it counts no grant and asks none.
	g.calls = 0
	if ok, _ := c.Can(ctx, person, See, Repo("acme/app")); ok || g.calls != 0 {
		t.Errorf("a repository without its chain: ok %v, grants asked %d times", ok, g.calls)
	}

	for _, bad := range [][]Grant{
		{{Level: Org("gh:2", "other"), Role: Owner}},
		{{Level: ProjectIn("p-2", "Web", testOrg).plain(), Role: Owner}},
		{{Level: testOrg, Role: Role(42)}},
		{{Level: testOrg, Role: Role(-1)}},
	} {
		c := Checker{Roles: &roleAt{}, Grants: &fakeGrants{grants: bad}}
		if ok, why := c.Can(ctx, person, See, testRepo); ok || why.Reason != NoRole || why.Grant != None {
			t.Errorf("grants %+v: ok %v, why %+v; want refused", bad, ok, why)
		}
	}

	// The highest of the code host role and the grants counts.
	c = Checker{Roles: &roleAt{roles: map[Kind]Role{Repository: Member}}, Grants: &fakeGrants{grants: []Grant{{Level: testOrg, Role: Viewer}, {Level: testProject.plain(), Role: Admin}}}}
	if ok, why := c.Can(ctx, person, RevokeSecret, testRepo); !ok || why.Role != Admin || why.Grant != Admin {
		t.Errorf("member with an admin grant: ok %v, why %+v", ok, why)
	}
	// A grant never makes up for a code host role on a code host action.
	if ok, why := c.Can(ctx, person, EditSettings, testRepo); ok || why.Reason != NoRole || why.Role != Member {
		t.Errorf("edit settings with an admin grant: ok %v, why %+v; want refused as a member", ok, why)
	}
}

// Grants never apply through agents or the connector, nor from somewhere
// unknown or for an account the check can't name; the grant source isn't
// even asked.
func TestGrantsNeverCountForAgents(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, who := range []Who{
		{Login: "ana", AccountID: 7, Via: ViaAgentKey},
		{Login: "ana", AccountID: 7, Via: ViaConnector},
		{Login: "ana", AccountID: 7},
		{Login: "ana", AccountID: 7, Via: Via(9)},
		{Login: "ana", Via: ViaWeb},
	} {
		g := &fakeGrants{grants: []Grant{{Level: testOrg, Role: Owner}}}
		c := Checker{Roles: &roleAt{}, Grants: g}
		for _, a := range []Action{See, Pause, TightenSettings, Connect, RevokeSecret} {
			if ok, why := c.Can(ctx, who, a, testRepo); ok || why.Reason != NoRole || why.Grant != None {
				t.Errorf("%+v, %v: ok %v, why %+v; want refused", who, a, ok, why)
			}
		}
		if ok, _ := c.Can(ctx, who, GrantAdmins, testOrg); ok {
			t.Errorf("%+v granted admins with an owner grant", who)
		}
		if g.calls != 0 {
			t.Errorf("%+v: grants asked %d times", who, g.calls)
		}
	}
	// With no grant source, no grant counts (today's callers).
	if ok, why := (Checker{Roles: &roleAt{}}).Can(ctx, person, See, testRepo); ok || why.Reason != NoRole {
		t.Errorf("no grant source: ok %v, why %+v", ok, why)
	}
}

// A grant source that can't answer refuses a write and shows no extra role
// on a read; a code host role that is enough doesn't need it.
func TestGrantSourceDownFailsClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	down := errors.New("database down")
	g := &fakeGrants{grants: []Grant{{Level: testOrg, Role: Owner}}, err: down}
	c := Checker{Roles: &roleAt{roles: map[Kind]Role{Repository: Viewer}}, Grants: g}
	for _, a := range []Action{Pause, TightenSettings, Connect, RevokeSecret} {
		ok, why := c.Can(ctx, person, a, testRepo)
		if ok || why.Reason != NotAnswered || !errors.Is(why.Err, down) || why.Grant != None {
			t.Errorf("%v with grants down: ok %v, why %+v; want not answered", a, ok, why)
		}
	}
	if ok, why := c.Can(ctx, person, GrantMembers, testOrg); ok || why.Reason != NotAnswered {
		t.Errorf("grant members with grants down: ok %v, why %+v", ok, why)
	}
	// A read shows the code host role only.
	if ok, why := c.Shown(ctx, person, TightenSettings, testRepo); ok || why.Reason != NoRole || why.Role != Viewer || why.Grant != None {
		t.Errorf("shown with grants down: ok %v, why %+v; want a viewer's", ok, why)
	}
	c.Roles = &roleAt{}
	if ok, why := c.Can(ctx, person, See, testRepo); ok || why.Reason != NoRole || why.Role != None {
		t.Errorf("see with grants down and no code host role: ok %v, why %+v", ok, why)
	}
	// A code host admin isn't held up by the grant source.
	g.calls = 0
	c.Roles = &roleAt{roles: map[Kind]Role{Repository: Admin}}
	if ok, why := c.Can(ctx, person, TightenSettings, testRepo); !ok || g.calls != 0 {
		t.Errorf("code host admin with grants down: ok %v (%+v), grants asked %d times", ok, why, g.calls)
	}
}

// A code host that can't answer still refuses unless a grant alone is
// enough for an action grants may do.
func TestCodeHostDownWithGrants(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	down := errors.New("code host down")
	c := Checker{Roles: &fakeRoles{err: down}, Grants: &fakeGrants{grants: []Grant{{Level: testOrg, Role: Member}}}}
	if ok, why := c.Can(ctx, person, Pause, testRepo); !ok || why.Grant != Member {
		t.Errorf("pause with a member grant, code host down: ok %v, why %+v", ok, why)
	}
	for _, a := range []Action{TightenSettings, Work, EditSettings} {
		if ok, why := c.Can(ctx, person, a, testRepo); ok || why.Reason != NotAnswered || !errors.Is(why.Err, down) {
			t.Errorf("%v with a member grant, code host down: ok %v, why %+v; want not answered", a, ok, why)
		}
	}
}

// Levels the check doesn't know refuse without asking either source.
func TestUnknownLevels(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	other := Org("gh:2", "other")
	many := make([]Level, MaxWithin+1)
	for i := range many {
		many[i] = ProjectIn(fmt.Sprint("p-", i), "P", testOrg).plain()
	}
	many[MaxWithin] = testOrg
	for name, l := range map[string]Level{
		"repository in another owner's organization": Repo("acme/app").In(other),
		"organization not last":                      Repo("acme/app").In(testOrg, testProject.plain()),
		"project with its own levels above":          Repo("acme/app").In(testProject, testOrg),
		"repository above a repository":              Repo("acme/app").In(Repo("acme/x"), testOrg),
		"two organizations":                          Repo("acme/app").In(testOrg, testOrg),
		"too many levels above":                      Repo("acme/app").In(many...),
		"organization without a key":                 Org("", "acme"),
		"organization without a name":                Org("gh:1", ""),
		"organization with a slash":                  Org("gh:1", "acme/app"),
		"organization with levels above":             testOrg.In(testOrg),
		"project without its organization":           Level{Kind: Project, ID: "p-1", Name: "P"},
		"project in a project":                       ProjectIn("p-1", "P", testProject.plain()),
		"project without a key":                      ProjectIn("", "P", testOrg),
		"project in an organization without a key":   ProjectIn("p-1", "P", Org("", "acme")),
		"unknown kind":                               {Kind: Kind(9), Name: "acme", ID: "x"},
	} {
		src, g := &roleAt{roles: map[Kind]Role{Repository: Owner, Organization: Owner}}, &fakeGrants{grants: []Grant{{Level: testOrg, Role: Owner}}}
		ok, why := Checker{Roles: src, Grants: g}.Can(ctx, person, See, l)
		if ok || why.Reason != Unknown || !errors.Is(why.Err, ErrUnknown) || len(src.asked) != 0 || g.calls != 0 {
			t.Errorf("%s: ok %v, why %+v, sources asked %d and %d times", name, ok, why, len(src.asked), g.calls)
		}
	}
	// Up to MaxWithin levels above is fine.
	if ok, why := (Checker{Roles: &roleAt{roles: map[Kind]Role{Repository: Viewer}}}).Can(ctx, person, See, Repo("ACME/app").In(many[1:]...)); !ok {
		t.Errorf("MaxWithin levels above: ok %v, why %+v", ok, why)
	}
}

func TestForGrant(t *testing.T) {
	t.Parallel()
	for role, want := range map[Role]Action{Viewer: GrantMembers, Member: GrantMembers, Admin: GrantAdmins, Owner: GrantAdmins, None: 0, Role(42): 0} {
		if got := ForGrant(role); got != want {
			t.Errorf("ForGrant(%v) = %v, want %v", role, got, want)
		}
	}
	// No action refuses, even for an owner.
	if ok, _ := (Checker{Roles: &roleAt{roles: map[Kind]Role{Organization: Owner}}}).Can(context.Background(), person, ForGrant(None), testOrg); ok {
		t.Error("granting no role was allowed")
	}
	for _, a := range []Action{Pause, TightenSettings, GrantMembers, GrantAdmins, EndGrants} {
		if !a.Writes() || a.CodeHostOnly() || a.String() == "unknown action" {
			t.Errorf("%v: writes %v, code host only %v", a, a.Writes(), a.CodeHostOnly())
		}
	}
}

// A session signed in only through an organization's own provider has a
// Mergepace account and no code host ID: its account grants at that
// organization count by the account (#5171), never at another
// organization, never for an action only a code host role allows, and it
// has no code host role. Without an account, nothing counts.
func TestCompanyOnlyAccountGrants(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	acme := SignIn{Provider: "idp-acme", Org: testOrg, Tenant: "t-acme"}
	who := Who{Account: 42, Via: ViaWeb, Session: &Session{SignIns: []SignIn{acme}}}
	other := Org("gh:2", "beta")
	g := &fakeGrants{grants: []Grant{{Level: testOrg, Role: Admin}, {Level: other, Role: Owner}}}
	roles := &roleAt{roles: map[Kind]Role{Repository: Owner, Organization: Owner}}
	c := Checker{Roles: roles, Grants: g}
	for _, a := range []Action{See, Pause, TightenSettings, Connect} {
		if ok, why := c.Can(ctx, who, a, testRepo); !ok || why.Grant != Admin {
			t.Errorf("%v at the organization's repository: ok %v, why %+v", a, ok, why)
		}
	}
	for _, a := range []Action{Work, EditSettings, ChangeConnection} {
		if ok, why := c.Can(ctx, who, a, testRepo); ok || !why.SignIn.CodeHost {
			t.Errorf("%v (code host only): ok %v, why %+v", a, ok, why)
		}
	}
	if ok, _ := c.Can(ctx, who, See, other); ok {
		t.Error("a grant at another organization counted for a company-only session")
	}
	if len(roles.asked) != 0 {
		t.Errorf("the code host was asked for a session with no code host sign-in: %v", roles.asked)
	}
	if role, err := c.Role(ctx, who, testRepo, true); role != None || err != nil {
		t.Errorf("code host role %v, %v; want none", role, err)
	}
	noAccount := who
	noAccount.Account = 0
	if ok, _ := c.Can(ctx, noAccount, See, testRepo); ok {
		t.Error("grants counted without an account")
	}
	agent := who
	agent.Via = ViaAgentKey
	if ok, _ := c.Can(ctx, agent, See, testRepo); ok {
		t.Error("grants counted through an agent key")
	}
}

// A code host session's grants are unchanged by the account ID: with only
// the code host ID, or with both, the same grants count.
func TestCodeHostSessionGrantsUnchanged(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, who := range []Who{person, {Login: "ana", AccountID: 7, Account: 42, Via: ViaWeb}} {
		g := &fakeGrants{grants: []Grant{{Level: testOrg, Role: Member}}}
		c := Checker{Roles: &roleAt{}, Grants: g}
		if ok, why := c.Can(ctx, who, Pause, testRepo); !ok || why.Grant != Member {
			t.Errorf("%+v: ok %v, why %+v", who, ok, why)
		}
		if ok, _ := c.Can(ctx, who, Work, testRepo); ok {
			t.Errorf("%+v: a grant allowed work", who)
		}
	}
}
