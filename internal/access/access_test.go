package access

import (
	"context"
	"errors"
	"testing"
)

// fakeRoles answers role or err, and records the last call.
type fakeRoles struct {
	role  Role
	err   error
	calls int
	fresh bool
	who   Who
	level Level
}

func (f *fakeRoles) Role(_ context.Context, who Who, level Level, fresh bool) (Role, error) {
	f.calls++
	f.who, f.level, f.fresh = who, level, fresh
	return f.role, f.err
}

func TestFromCodeHost(t *testing.T) {
	t.Parallel()
	for perm, want := range map[string]Role{
		"admin": Admin, "ADMIN": Admin, "maintain": Member, "write": Member,
		"triage": Viewer, "read": Viewer, "none": None, "": None, "owner": None, "push": None,
	} {
		if got := FromCodeHost(perm); got != want {
			t.Errorf("FromCodeHost(%q) = %v, want %v", perm, got, want)
		}
	}
	for r, want := range map[Role]string{None: "none", Viewer: "read", Member: "write", Admin: "admin", Owner: "admin", Role(-1): "none", Role(99): "admin"} {
		if got := r.CodeHost(); got != want {
			t.Errorf("%v.CodeHost() = %q, want %q", r, got, want)
		}
	}
}

func TestCan(t *testing.T) {
	t.Parallel()
	who := Who{Login: "ana", AccountID: 7}
	repo := Repo("acme/app")
	cases := []struct {
		name   string
		role   Role
		action Action
		ok     bool
		fresh  bool
	}{
		{"viewer sees", Viewer, See, true, false},
		{"none can't see", None, See, false, false},
		{"viewer can't work", Viewer, Work, false, true},
		{"member works", Member, Work, true, true},
		{"admin works", Admin, Work, true, true},
		{"member can't edit settings", Member, EditSettings, false, true},
		{"admin edits settings", Admin, EditSettings, true, true},
		{"owner edits settings", Owner, EditSettings, true, true},
		{"member can't connect", Member, Connect, false, true},
		{"admin connects", Admin, Connect, true, true},
		{"member can't change a connection in use", Member, ChangeConnection, false, true},
		{"admin changes a connection in use", Admin, ChangeConnection, true, true},
		{"member can't revoke a secret", Member, RevokeSecret, false, true},
		{"admin revokes a secret", Admin, RevokeSecret, true, true},
		{"a role out of range is none", Role(42), See, false, false},
		{"a negative role is none", Role(-3), See, false, false},
	}
	for _, c := range cases {
		f := &fakeRoles{role: c.role}
		ok, why := Checker{Roles: f}.Can(context.Background(), who, c.action, repo)
		if ok != c.ok {
			t.Errorf("%s: Can = %v, want %v (%+v)", c.name, ok, c.ok, why)
		}
		wantReason := NoRole
		if c.ok {
			wantReason = Allowed
		}
		if why.Reason != wantReason || why.Err != nil {
			t.Errorf("%s: why = %+v, want reason %v", c.name, why, wantReason)
		}
		if f.calls != 1 || f.fresh != c.fresh || f.who != who || !same(f.level, repo) || f.level.Within != nil {
			t.Errorf("%s: source called %d times, fresh %v, who %+v, level %+v; want once, fresh %v", c.name, f.calls, f.fresh, f.who, f.level, c.fresh)
		}
	}
}

func TestCanFailsClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	who := Who{Login: "ana", AccountID: 7}
	down := errors.New("code host down")

	// The source can't answer: refused, even for an admin's kept role.
	f := &fakeRoles{role: Admin, err: down}
	for _, a := range []Action{See, Work, EditSettings} {
		ok, why := Checker{Roles: f}.Can(ctx, who, a, Repo("acme/app"))
		if ok || why.Reason != NotAnswered || !errors.Is(why.Err, down) || why.Role != None {
			t.Errorf("%v with the source down: ok %v, why %+v", a, ok, why)
		}
	}

	// No source at all.
	if ok, why := (Checker{}).Can(ctx, who, See, Repo("acme/app")); ok || why.Reason != NotAnswered || !errors.Is(why.Err, ErrNoSource) {
		t.Errorf("no source: ok %v, why %+v", ok, why)
	}

	// Unknown actions and levels never ask the source.
	f = &fakeRoles{role: Owner}
	for _, c := range []struct {
		a Action
		l Level
	}{
		{0, Repo("acme/app")},
		{Action(99), Repo("acme/app")},
		{See, Level{Name: "acme/app"}},
		{See, Level{Kind: Kind(9), Name: "acme/app"}},
		{See, Repo("")},
		{See, Repo("acme")},
		{See, Repo("/app")},
		{See, Repo("acme/")},
		{See, Repo("acme/app/x")},
	} {
		ok, why := Checker{Roles: f}.Can(ctx, who, c.a, c.l)
		if ok || why.Reason != Unknown || !errors.Is(why.Err, ErrUnknown) {
			t.Errorf("Can(%v, %+v): ok %v, why %+v", c.a, c.l, ok, why)
		}
	}
	if f.calls != 0 {
		t.Errorf("source asked %d times for unknown actions or levels", f.calls)
	}
}

func TestShownMayUseKeptAnswer(t *testing.T) {
	t.Parallel()
	f := &fakeRoles{role: Admin}
	ok, _ := Checker{Roles: f}.Shown(context.Background(), Who{Login: "ana", AccountID: 7}, EditSettings, Repo("acme/app"))
	if !ok || f.fresh {
		t.Errorf("Shown: ok %v, fresh %v; want true, false", ok, f.fresh)
	}
	f = &fakeRoles{role: Member}
	if ok, why := (Checker{Roles: f}).Shown(context.Background(), Who{Login: "ana"}, EditSettings, Repo("acme/app")); ok || why.Reason != NoRole {
		t.Errorf("Shown for a member: ok %v, why %+v", ok, why)
	}
}

func TestRole(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	down := errors.New("down")
	f := &fakeRoles{role: Admin, err: down}
	if r, err := (Checker{Roles: f}).Role(ctx, Who{}, Repo("acme/app"), true); r != None || !errors.Is(err, down) {
		t.Errorf("Role with the source down = %v, %v", r, err)
	}
	f = &fakeRoles{role: Member}
	if r, err := (Checker{Roles: f}).Role(ctx, Who{}, Repo("acme"), true); r != None || err != nil || f.calls != 0 {
		t.Errorf("Role at an unknown level = %v, %v (source asked %d times)", r, err, f.calls)
	}
	if r, err := (Checker{Roles: f}).Role(ctx, Who{}, Repo("acme/app"), true); r != Member || err != nil || !f.fresh {
		t.Errorf("Role = %v, %v, fresh %v", r, err, f.fresh)
	}
	if r, err := (Checker{}).Role(ctx, Who{}, Repo("acme/app"), false); r != None || !errors.Is(err, ErrNoSource) {
		t.Errorf("Role with no source = %v, %v", r, err)
	}
}

// Allows is Can's comparison on a role already read; an unknown action or
// a role out of range refuses. Work, settings and changing a connection in
// use are for code host roles alone.
func TestAllows(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		role   Role
		action Action
		ok     bool
	}{
		{Admin, Connect, true}, {Admin, ChangeConnection, true}, {Admin, RevokeSecret, true}, {Owner, ChangeConnection, true},
		{Member, Connect, false}, {Member, ChangeConnection, false}, {Member, RevokeSecret, false}, {Member, Work, true},
		{Viewer, See, true}, {None, See, false},
		{Owner, Action(0), false}, {Owner, Action(99), false}, {Role(42), See, false}, {Role(-1), See, false},
	} {
		if got := Allows(c.role, c.action); got != c.ok {
			t.Errorf("Allows(%v, %v) = %v, want %v", c.role, c.action, got, c.ok)
		}
	}
	for a, want := range map[Action]bool{See: false, Work: true, EditSettings: true, Connect: false, ChangeConnection: true, RevokeSecret: false, Action(0): false} {
		if got := a.CodeHostOnly(); got != want {
			t.Errorf("%v.CodeHostOnly() = %v, want %v", a, got, want)
		}
	}
	for _, a := range []Action{Connect, ChangeConnection, RevokeSecret} {
		if !a.Writes() {
			t.Errorf("%v doesn't write: its role would be read from a kept answer", a)
		}
	}
}

// An organization or a project is the same level by its kind and stable
// key, whatever its name now: a renamed one keeps its grants, another
// level with the old name gets none of them. A repository, with no key,
// is named by its name.
func TestGrantsCountAfterARename(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	// The grants were made under the old names; the levels are named
	// anew.
	renamedOrg := Org(testOrg.ID, "acme-inc")
	renamedProject := ProjectIn(testProject.ID, "Phone app", renamedOrg)
	repo := Repo("acme-inc/app").In(renamedProject.plain(), renamedOrg)
	for _, c := range []struct {
		name  string
		grant Grant
		level Level
	}{
		{"organization renamed", Grant{Level: testOrg, Role: Admin}, renamedOrg},
		{"organization renamed, at its repository", Grant{Level: testOrg, Role: Admin}, repo},
		{"project renamed", Grant{Level: testProject.plain(), Role: Admin}, renamedProject},
		{"project renamed, at its repository", Grant{Level: testProject.plain(), Role: Admin}, repo},
	} {
		g := &fakeGrants{grants: []Grant{c.grant}}
		ok, why := Checker{Roles: &roleAt{}, Grants: g}.Can(ctx, person, Connect, c.level)
		if !ok || why.Grant != Admin {
			t.Errorf("%s: ok %v, why %+v; want the grant counted", c.name, ok, why)
		}
	}
	// Another level that took the old name doesn't get the grants.
	other := Org("gh:2", testOrg.Name)
	g := &fakeGrants{grants: []Grant{{Level: Org(testOrg.ID, "acme"), Role: Owner}}}
	if ok, why := (Checker{Roles: &roleAt{}, Grants: g}).Can(ctx, person, See, other); ok || why.Grant != None {
		t.Errorf("another organization with the old name: ok %v, why %+v; want refused", ok, why)
	}
	for _, c := range []struct {
		a, b Level
		want bool
	}{
		{testOrg, Org(testOrg.ID, "renamed"), true},
		{testOrg, Org("gh:2", testOrg.Name), false},
		{Org("", "acme"), Org("", "acme"), false},
		{testOrg, Level{Kind: Project, Name: testOrg.Name, ID: testOrg.ID}, false},
		{Repo("acme/app"), Repo("acme/app"), true},
		{Repo("acme/app"), Repo("acme/web"), false},
	} {
		if got := same(c.a, c.b); got != c.want {
			t.Errorf("same(%+v, %+v) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

// Widening or opening a connection's scope to lower levels needs Owner,
// by grant or as the code host organization owner; an Admin by grant, who
// may add and test connections, is refused with who can do it. It applies
// only above a repository.
func TestWidenConnectionNeedsOwner(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, level := range []Level{testOrg, testProject} {
		for _, role := range []Role{Member, Admin, Owner} {
			g := &fakeGrants{grants: []Grant{{Level: testOrg, Role: role}}}
			ok, why := Checker{Roles: &roleAt{}, Grants: g}.Can(ctx, person, WidenConnection, level)
			if want := role == Owner; ok != want || why.Needs != Owner {
				t.Errorf("%v, %v by grant: ok %v, why %+v; want %v, needs owner", level.Kind, role, ok, why, want)
			}
			if role == Admin {
				if ok, _ := (Checker{Roles: &roleAt{}, Grants: g}).Can(ctx, person, Connect, level); !ok {
					t.Errorf("%v, admin by grant can't connect", level.Kind)
				}
				if ok || why.Reason != NoRole || why.Grant != Admin || !g.fresh {
					t.Errorf("%v, admin by grant: why %+v, fresh %v; want no role, read fresh", level.Kind, why, g.fresh)
				}
			}
			src := &roleAt{roles: map[Kind]Role{Organization: role}}
			if ok, _ := (Checker{Roles: src}).Can(ctx, person, WidenConnection, level); ok != (role == Owner) {
				t.Errorf("%v, %v by code host: ok %v", level.Kind, role, ok)
			}
		}
	}
	// A repository has no levels below: not an action there.
	g := &fakeGrants{grants: []Grant{{Level: testOrg, Role: Owner}}}
	if ok, why := (Checker{Roles: &roleAt{roles: map[Kind]Role{Repository: Owner}}, Grants: g}).Can(ctx, person, WidenConnection, testRepo); ok || why.Reason != Unknown {
		t.Errorf("at a repository: ok %v, why %+v; want unknown", ok, why)
	}
	if !WidenConnection.Writes() || WidenConnection.CodeHostOnly() {
		t.Error("widening a connection must write (read fresh) and be open to an Owner grant")
	}
	if got, want := WhoCan(WidenConnection, testProject), "Only an owner of Mobile app or of acme can widen a connection's scope. Ask one of them."; got != want {
		t.Errorf("WhoCan = %q, want %q", got, want)
	}
	if got, want := WhoCan(WidenConnection, testOrg), "Only an owner of acme can widen a connection's scope. Ask one of them."; got != want {
		t.Errorf("WhoCan = %q, want %q", got, want)
	}
	if got, want := WhoCan(Pause, testRepo), "Only a member of acme/app or of Mobile app or of acme can pause agents. Ask one of them."; got != want {
		t.Errorf("WhoCan = %q, want %q", got, want)
	}
	for _, c := range []struct {
		a Action
		l Level
	}{{WidenConnection, testRepo}, {Action(0), testOrg}, {See, Repo("acme")}} {
		if got := WhoCan(c.a, c.l); got != "" {
			t.Errorf("WhoCan(%v, %+v) = %q, want none", c.a, c.l, got)
		}
	}
}
