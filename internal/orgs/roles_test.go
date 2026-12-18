package orgs_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/access"
	"github.com/mergepace/mergepace/internal/codehost"
	"github.com/mergepace/mergepace/internal/codehost/codehosttest"
	"github.com/mergepace/mergepace/internal/orgs"
)

// hostRoles is orgs.HostRoles over code host adapters by host: each
// repository's role from its host's Role (codehost.Host), each code
// account's owners from owners. It counts the reads and can fail one
// host's.
type hostRoles struct {
	hosts  map[string]codehost.Host
	owners map[orgs.Account][]string // logins
	down   string                    // a host whose reads fail
	reads  int
	fresh  []bool
}

var errDown = errors.New("the host is down")

func (h *hostRoles) AccountRole(_ context.Context, a orgs.Account, who orgs.Person, fresh bool) (codehost.Role, error) {
	h.reads++
	h.fresh = append(h.fresh, fresh)
	if a.Host == h.down {
		return codehost.RoleNone, errDown
	}
	for owner, logins := range h.owners {
		if owner.Host == a.Host && owner.OwnerID == a.OwnerID {
			for _, l := range logins {
				if l == who.Login {
					return codehost.RoleOwner, nil
				}
			}
		}
	}
	return codehost.RoleNone, nil
}

func (h *hostRoles) RepoRole(ctx context.Context, r orgs.Repo, who orgs.Person, fresh bool) (codehost.Role, error) {
	h.reads++
	h.fresh = append(h.fresh, fresh)
	if r.Account.Host == h.down {
		return codehost.RoleNone, errDown
	}
	host, ok := h.hosts[r.Account.Host]
	if !ok {
		return codehost.RoleNone, nil
	}
	return host.Role(ctx, r.ID, who.Login)
}

// adminHost is a code host where admins are admin on every repository
// and members are members: the made-up host (codehosttest.Fake) gives
// write only.
type adminHost struct {
	*codehosttest.Fake
	admins map[string]bool
}

func (a adminHost) Role(ctx context.Context, id, login string) (codehost.Role, error) {
	if a.admins[login] {
		return codehost.RoleAdmin, nil
	}
	return a.Fake.Role(ctx, id, login)
}

// An organization FABRIKAM with three code accounts on three hosts: a
// host-a one, a host-b one and the made-up host.
func threeHosts() (*hostRoles, []orgs.Account, []orgs.Repo) {
	gh := codehosttest.NewFake("mia")
	gh.AddRepo("1", "fabrikam/app")
	gl := codehosttest.NewFake()
	gl.AddRepo("2", "fabrikam-group/api")
	fk := codehosttest.NewFake("mia")
	fk.AddRepo("3", "made-up/tool")
	accounts := []orgs.Account{
		{Host: "host-a.example", OwnerID: "100", Login: "fabrikam"},
		{Host: "host-b.example", OwnerID: "7", Login: "fabrikam-group"},
		{Host: codehosttest.FakeKind, OwnerID: "o-made-up", Login: "made-up"},
	}
	repos := []orgs.Repo{
		{Account: accounts[0], ID: "1", Path: "fabrikam/app"},
		{Account: accounts[1], ID: "2", Path: "fabrikam-group/api"},
		{Account: accounts[2], ID: "3", Path: "made-up/tool"},
	}
	h := &hostRoles{
		hosts: map[string]codehost.Host{
			"host-a.example":      adminHost{Fake: gh, admins: map[string]bool{"ada": true}},
			"host-b.example":      adminHost{Fake: gl, admins: map[string]bool{"ada": true, "bo": true}},
			codehosttest.FakeKind: fk,
		},
		owners: map[orgs.Account][]string{
			{Host: "host-a.example", OwnerID: "100"}: {"olga"},
			{Host: "host-b.example", OwnerID: "7"}:   {"olga", "gil"},
		},
	}
	return h, accounts, repos
}

func TestRoleFrom(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		f    orgs.Facts
		want access.Role
	}{
		{orgs.Facts{}, access.None},
		{orgs.Facts{Maker: true}, access.Owner},
		{orgs.Facts{OwnsLinked: true}, access.Owner},
		{orgs.Facts{Best: codehost.RoleOwner}, access.Member},
		{orgs.Facts{Best: codehost.RoleAdmin}, access.Member},
		{orgs.Facts{Best: codehost.RoleMember}, access.Member},
		{orgs.Facts{Best: codehost.RoleViewer}, access.Viewer},
		{orgs.Facts{Best: "something new"}, access.None},
	} {
		if got := orgs.RoleFrom(c.f); got != c.want {
			t.Errorf("RoleFrom(%+v) = %v, want %v", c.f, got, c.want)
		}
	}
}

// Roles at the organization: its maker and the owners of its linked
// code accounts are Owner; write on one of its repositories is Member;
// nothing else is a role. A host that can't answer gives nothing.
func TestRole(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, accounts, repos := threeHosts()
	o := orgs.Org{ID: "0190f000-0000-7000-8000-000000000001", Name: "FABRIKAM", MadeBy: orgs.Person{ID: "42", Login: "alex"}}
	for _, c := range []struct {
		who  orgs.Person
		want access.Role
	}{
		{orgs.Person{ID: "42", Login: "alex"}, access.Owner},
		// The maker by account ID: a renamed login is still the maker,
		// another account under the maker's old login isn't.
		{orgs.Person{ID: "42", Login: "alex-renamed"}, access.Owner},
		{orgs.Person{ID: "43", Login: "alex"}, access.None},
		{orgs.Person{ID: "5", Login: "olga"}, access.Owner}, // owner of two linked accounts
		{orgs.Person{ID: "6", Login: "gil"}, access.Owner},  // owner of the host-b one only
		{orgs.Person{ID: "7", Login: "ada"}, access.Member}, // admin of repositories, not owner
		{orgs.Person{ID: "8", Login: "mia"}, access.Member}, // write on the made-up host
		{orgs.Person{ID: "9", Login: "nobody"}, access.None},
	} {
		if got := orgs.Role(ctx, o, accounts, repos, c.who, h, true); got != c.want {
			t.Errorf("Role(%s) = %v, want %v", c.who.Login, got, c.want)
		}
	}
	// An organization Mergepace made (no maker) has no maker role.
	if got := orgs.Role(ctx, orgs.Org{ID: o.ID}, nil, nil, orgs.Person{}, h, true); got != access.None {
		t.Errorf("no maker: %v, want none", got)
	}
	if got := orgs.Role(ctx, o, accounts, repos, orgs.Person{ID: "5", Login: "olga"}, nil, true); got != access.None {
		t.Errorf("no host roles: %v, want none", got)
	}
	h.down = "host-b.example"
	if got := orgs.Role(ctx, o, accounts, repos, orgs.Person{ID: "6", Login: "gil"}, h, true); got != access.None {
		t.Errorf("owner of a host that is down: %v, want none", got)
	}
}

// A change that can make rules looser at an organization needs admin on
// every repository it applies to, read fresh; the refusal names those
// where the person isn't. At an organization with no repository its
// Owner may save, nobody else.
func TestMayLoosen(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, _, repos := threeHosts()
	may := func(login string, rs []orgs.Repo, role access.Role) error {
		return orgs.MayLoosen(ctx, rs, role, orgs.Person{Login: login}, h)
	}
	if err := may("olga", repos[:2], access.Owner); err != nil {
		t.Errorf("owner of both code accounts: %v", err)
	}
	// Owner of both the host-a and host-b accounts, but not admin on
	// the made-up host's repository: refused, naming only that one, even
	// as the organization's Owner.
	var na *orgs.NotAdminError
	err := may("olga", repos, access.Owner)
	if !errors.As(err, &na) || na.Total != 1 || strings.Join(na.Repos, ",") != "made-up/tool" {
		t.Fatalf("not admin on one: %v", err)
	}
	if !strings.Contains(err.Error(), "made-up/tool") || strings.Contains(err.Error(), "fabrikam/app") {
		t.Errorf("refusal: %q", err)
	}
	// Admin of the repositories without owning their accounts.
	if err := may("ada", repos[:2], access.Member); err != nil {
		t.Errorf("admin on each: %v", err)
	}
	err = may("bo", repos, access.Member)
	if !errors.As(err, &na) || na.Total != 2 || strings.Join(na.Repos, ",") != "fabrikam/app,made-up/tool" {
		t.Fatalf("admin on one of three: %v", err)
	}
	// Write access is not admin.
	if err := may("mia", repos[2:], access.Member); !errors.As(err, &na) {
		t.Errorf("write on the repository: %v, want refused", err)
	}
	// Every read is fresh.
	for i, f := range h.fresh {
		if !f {
			t.Fatalf("read %d was not fresh", i)
		}
	}
	// A host that can't answer is not admin.
	h.down = "host-b.example"
	if err := may("ada", repos[:2], access.Member); !errors.As(err, &na) || strings.Join(na.Repos, ",") != "fabrikam-group/api" {
		t.Errorf("a host that is down: %v", err)
	}
	if err := orgs.MayLoosen(ctx, repos, access.Owner, orgs.Person{Login: "olga"}, nil); !errors.As(err, &na) || na.Total != 3 {
		t.Errorf("no host roles: %v", err)
	}

	// No repository yet: its Owner may, nobody else.
	if err := may("anyone", nil, access.Owner); err != nil {
		t.Errorf("empty, Owner: %v", err)
	}
	for _, role := range []access.Role{access.Admin, access.Member, access.None} {
		if err := may("anyone", nil, role); !errors.Is(err, orgs.ErrEmptyNeedsOwner) {
			t.Errorf("empty, %v: %v", role, err)
		}
	}

	// One read per code account the person owns, however many
	// repositories it has; at most MaxLoosenRepos of the others.
	h.down = ""
	many := make([]orgs.Repo, orgs.MaxLoosenRepos+1)
	for i := range many {
		many[i] = orgs.Repo{Account: repos[0].Account, ID: "1", Path: "fabrikam/app"}
	}
	h.reads = 0
	if err := may("olga", many, access.Owner); err != nil || h.reads != 1 {
		t.Errorf("owner, %d repositories: %v, %d reads", len(many), err, h.reads)
	}
	if err := may("ada", many, access.Member); !errors.Is(err, orgs.ErrTooManyRepos) {
		t.Errorf("not owner, %d repositories: %v", len(many), err)
	}
	// The refusal names at most five.
	six := make([]orgs.Repo, 6)
	for i := range six {
		six[i] = orgs.Repo{Account: repos[2].Account, ID: "3", Path: "made-up/t" + string(rune('a'+i))}
	}
	err = may("nobody", six, access.Member)
	if !errors.As(err, &na) || len(na.Repos) != 5 || na.Total != 6 || !strings.Contains(err.Error(), "and 1 more") {
		t.Errorf("six: %v", err)
	}
}

// Linking needs both roles: owner of the code account on its host and
// Admin of the organization; unlinking either.
func TestMayLinkAndUnlink(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, accounts, _ := threeHosts()
	gl := accounts[1]
	name := "group fabrikam-group on host-b"
	link := func(login string, role access.Role) error {
		return orgs.MayLink(ctx, gl, name, role, orgs.Person{Login: login}, h)
	}
	if err := link("gil", access.Admin); err != nil {
		t.Errorf("owner and Admin: %v", err)
	}
	var owner *orgs.NeedsAccountOwnerError
	if err := link("ada", access.Owner); !errors.As(err, &owner) || !strings.Contains(err.Error(), "Ask an owner of "+name) {
		t.Errorf("organization Owner, not owner of the code account: %v", err)
	}
	if err := link("gil", access.Member); !errors.Is(err, orgs.ErrLinkNeedsAdmin) {
		t.Errorf("owner of the code account, Member of the organization: %v", err)
	}
	h.down = gl.Host
	if err := link("gil", access.Owner); !errors.As(err, &owner) {
		t.Errorf("a host that is down: %v", err)
	}
	h.down = ""
	if err := orgs.MayLink(ctx, orgs.Account{Host: gl.Host}, name, access.Owner, orgs.Person{Login: "gil"}, h); !errors.Is(err, orgs.ErrNoAccount) {
		t.Errorf("no owner ID: %v", err)
	}

	unlink := func(login string, role access.Role) error {
		return orgs.MayUnlink(ctx, gl, role, orgs.Person{Login: login}, h)
	}
	if err := unlink("gil", access.None); err != nil {
		t.Errorf("owner of the code account: %v", err)
	}
	if err := unlink("ada", access.Admin); err != nil {
		t.Errorf("Admin of the organization: %v", err)
	}
	if err := unlink("ada", access.Member); !errors.Is(err, orgs.ErrUnlinkNeedsRole) {
		t.Errorf("neither: %v", err)
	}

	// Linked elsewhere: the other organization is named to the code
	// account's owners only.
	if got := orgs.LinkedElsewhereText("Acme", true); !strings.Contains(got, "Acme") {
		t.Errorf("to an owner: %q", got)
	}
	if got := orgs.LinkedElsewhereText("Acme", false); strings.Contains(got, "Acme") {
		t.Errorf("to anyone else: %q", got)
	}
}

// A project holds only repositories of its organization's linked code
// accounts.
func TestHolds(t *testing.T) {
	t.Parallel()
	s, _, _ := service(t)
	ctx := context.Background()
	a, err := s.Make(ctx, "FABRIKAM", alice)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Make(ctx, "Acme", alice)
	if err != nil {
		t.Fatal(err)
	}
	_, accounts, _ := threeHosts()
	if err := s.Link(ctx, a.ID, accounts[0], alice); err != nil {
		t.Fatal(err)
	}
	if err := s.Link(ctx, a.ID, accounts[1], alice); err != nil {
		t.Fatal(err)
	}
	if err := s.Link(ctx, b.ID, accounts[2], alice); err != nil {
		t.Fatal(err)
	}
	for _, acc := range accounts[:2] {
		if err := s.Holds(ctx, a.ID, acc); err != nil {
			t.Errorf("%s in its own organization: %v", acc.Login, err)
		}
	}
	if err := s.Holds(ctx, a.ID, accounts[2]); !errors.Is(err, orgs.ErrNotInOrg) {
		t.Errorf("another organization's code account: %v", err)
	}
	unlinked := orgs.Account{Host: "host-c.example", OwnerID: "9"}
	if err := s.Holds(ctx, a.ID, unlinked); !errors.Is(err, orgs.ErrNotInOrg) {
		t.Errorf("an unlinked code account: %v", err)
	}
	if err := s.Unlink(ctx, a.ID, accounts[1], alice); err != nil {
		t.Fatal(err)
	}
	if err := s.Holds(ctx, a.ID, accounts[1]); !errors.Is(err, orgs.ErrNotInOrg) {
		t.Errorf("after unlinking: %v", err)
	}
	if err := s.Holds(ctx, "", accounts[0]); !errors.Is(err, orgs.ErrNotInOrg) {
		t.Errorf("no organization: %v", err)
	}
}
