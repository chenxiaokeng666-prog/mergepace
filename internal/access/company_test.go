package access

import (
	"context"
	"errors"
	"testing"
	"time"
)

// fakeStops answers stops or err, and counts its calls.
type fakeStops struct {
	stops []Stop
	err   error
	calls int
}

func (f *fakeStops) Stopped(context.Context, Who, []Level) ([]Stop, error) {
	f.calls++
	return f.stops, f.err
}

// fakeRequires answers required or err for every organization, and records
// which it was asked about.
type fakeRequires struct {
	required bool
	err      error
	asked    []Level
}

func (f *fakeRequires) Required(_ context.Context, org Level) (bool, error) {
	f.asked = append(f.asked, org)
	return f.required, f.err
}

var (
	// t0 is the fake clock's now.
	t0       = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	fakeNow  = func() time.Time { return t0 }
	otherOrg = Org("gh:2", "beta")
	otherRep = Repo("beta/api").In(otherOrg)
	// A group grant of testOrg's own provider, and a sign-in that carries it.
	groupAdmin = Grant{Level: testOrg, Role: Admin, Provider: "idp-acme", Tenant: "t-acme", Group: "g-eng"}
	acmeSignIn = SignIn{Provider: "idp-acme", Org: testOrg, Tenant: "t-acme", At: t0.Add(-10 * time.Minute), Groups: []string{"g-eng"}}
)

// company is who signed in through sign-ins only (no code host sign-in in
// this session unless codeHost).
func company(codeHost bool, signIns ...SignIn) Who {
	return Who{Login: "ana", AccountID: 7, Via: ViaWeb, Session: &Session{SignIns: signIns, CodeHost: codeHost}}
}

// checker has no code host role anywhere, the grants given, no stops and
// the fake clock.
func checker(grants ...Grant) (Checker, *roleAt, *fakeStops) {
	src, st := &roleAt{}, &fakeStops{}
	return Checker{Roles: src, Grants: &fakeGrants{grants: grants}, Stops: st, Now: fakeNow}, src, st
}

// A group grant counts for a sign-in in this session through the
// organization's own provider, with the same provider config, tenant and
// group; it reaches down to the organization's repositories.
func TestGroupGrantFromTheOrganizationsProvider(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c, _, st := checker(groupAdmin)
	for _, a := range []Action{See, TightenSettings, Connect} {
		if ok, why := c.Can(ctx, company(false, acmeSignIn), a, testRepo); !ok || why.Grant != Admin {
			t.Errorf("%v with the group's sign-in: ok %v, why %+v", a, ok, why)
		}
	}
	if st.calls == 0 {
		t.Error("stops never asked for a group grant")
	}
}

// Groups never match from a server-level method, another organization's
// provider, another tenant, another provider config of the same
// organization, or a sign-in without the group (the group left).
func TestGroupGrantNeverMatchesElsewhere(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	serverLevel := acmeSignIn
	serverLevel.Org = Level{}
	otherProvider := acmeSignIn
	otherProvider.Org = otherOrg
	otherTenant := acmeSignIn
	otherTenant.Tenant = "t-other"
	otherConfig := acmeSignIn
	otherConfig.Provider = "idp-acme-2"
	groupLeft := acmeSignIn
	groupLeft.Groups = []string{"g-sales"}
	repoAsOrg := acmeSignIn
	repoAsOrg.Org = Repo("gh:1/x")
	noName := acmeSignIn
	noName.Org = Org("gh:1", "")
	for name, s := range map[string]SignIn{
		"server-level method":              serverLevel,
		"another organization's provider":  otherProvider,
		"another tenant":                   otherTenant,
		"another provider config":          otherConfig,
		"the group left the session":       groupLeft,
		"a sign-in at a level not an org":  repoAsOrg,
		"an organization with no name":     noName,
		"a sign-in with no provider":       {Org: testOrg, Tenant: "t-acme", At: acmeSignIn.At, Groups: []string{"g-eng"}},
		"a sign-in with no time":           {Provider: "idp-acme", Org: testOrg, Tenant: "t-acme", Groups: []string{"g-eng"}},
		"a sign-in with the group too far": {Provider: "idp-acme", Org: testOrg, Tenant: "t-acme", At: acmeSignIn.At, Groups: append(make([]string, MaxGroups), "g-eng")},
	} {
		c, _, _ := checker(groupAdmin)
		for _, codeHost := range []bool{false, true} {
			for _, a := range []Action{See, TightenSettings} {
				if ok, why := c.Can(ctx, company(codeHost, s), a, testRepo); ok || why.Grant != None {
					t.Errorf("%s (code host %v), %v: ok %v, why %+v; want refused", name, codeHost, a, ok, why)
				}
				if ok, _ := c.Shown(ctx, company(codeHost, s), a, testRepo); ok {
					t.Errorf("%s (code host %v), %v: shown", name, codeHost, a)
				}
			}
		}
	}
	// A group grant naming its group only in part counts for nothing.
	for _, g := range []Grant{
		{Level: testOrg, Role: Admin, Provider: "idp-acme", Group: "g-eng"},
		{Level: testOrg, Role: Admin, Tenant: "t-acme", Group: "g-eng"},
		{Level: testOrg, Role: Admin, Provider: "idp-acme", Tenant: "t-acme"},
		{Level: testOrg, Role: Admin, Provider: "idp-acme"},
	} {
		c, _, _ := checker(g)
		if ok, why := c.Can(ctx, company(true, acmeSignIn), See, testRepo); ok {
			t.Errorf("grant %+v counted: %+v", g, why)
		}
	}
}

// A write relying on a group grant needs that provider's sign-in under 1
// hour old; a read takes any sign-in in this session.
func TestGroupGrantWritesNeedAnHourOldSignIn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c, _, _ := checker(groupAdmin)
	at := func(age time.Duration) Who {
		s := acmeSignIn
		s.At = t0.Add(-age)
		return company(false, s)
	}
	if ok, why := c.Can(ctx, at(59*time.Minute), TightenSettings, testRepo); !ok {
		t.Errorf("write with a 59-minute-old sign-in: ok %v, why %+v", ok, why)
	}
	ok, why := c.Can(ctx, at(time.Hour), TightenSettings, testRepo)
	if ok || why.Reason != NoRole || !signInIs(why.SignIn, SignInNeeded{Org: testOrg, Again: true}) {
		t.Errorf("write with an hour-old sign-in: ok %v, why %+v; want refused, sign in again", ok, why)
	}
	if got, want := why.SignInWords("the code host"), "Sign in again with your company (acme) to do this."; got != want {
		t.Errorf("words %q, want %q", got, want)
	}
	// Reads, and what a page offers, take the older sign-in.
	if ok, why := c.Can(ctx, at(5*time.Hour), See, testRepo); !ok {
		t.Errorf("see with a 5-hour-old sign-in: ok %v, why %+v", ok, why)
	}
	if ok, _ := c.Shown(ctx, at(5*time.Hour), TightenSettings, testRepo); !ok {
		t.Error("an old sign-in didn't show a stricter change")
	}
	// Another, newer sign-in through the same provider in the session counts.
	recent := acmeSignIn
	if ok, why := c.Can(ctx, company(false, at(3 * time.Hour).Session.SignIns[0], recent), TightenSettings, testRepo); !ok {
		t.Errorf("an old and a recent sign-in: ok %v, why %+v", ok, why)
	}
	// An account grant isn't held to the hour.
	c, _, _ = checker(Grant{Level: testOrg, Role: Admin})
	if ok, why := c.Can(ctx, at(5*time.Hour), TightenSettings, testRepo); !ok {
		t.Errorf("account grant with an old sign-in through its organization: ok %v, why %+v", ok, why)
	}
}

// A stop at the grant's level ends its group grant for sign-ins before the
// stop (or at its time); a newer sign-in brings it back. A stop elsewhere
// changes nothing.
func TestStoppedGroupGrants(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	stop := acmeSignIn.At.Add(time.Minute)
	for name, tc := range map[string]struct {
		stops []Stop
		at    time.Time
		ok    bool
	}{
		"sign-in before the stop":     {[]Stop{{Level: testOrg, At: stop}}, acmeSignIn.At, false},
		"sign-in at the stop's time":  {[]Stop{{Level: testOrg, At: stop}}, stop, false},
		"sign-in after the stop":      {[]Stop{{Level: testOrg, At: stop}}, stop.Add(time.Second), true},
		"newest stop wins":            {[]Stop{{Level: testOrg, At: stop.Add(-time.Hour)}, {Level: testOrg, At: stop}}, stop.Add(-time.Minute), false},
		"stop at another level":       {[]Stop{{Level: otherOrg, At: stop}}, acmeSignIn.At, true},
		"stop at a project, grant up": {[]Stop{{Level: testProject.plain(), At: stop}}, acmeSignIn.At, true},
	} {
		c, _, st := checker(groupAdmin)
		st.stops = tc.stops
		s := acmeSignIn
		s.At = tc.at
		ok, why := c.Can(ctx, company(false, s), TightenSettings, testRepo)
		if ok != tc.ok {
			t.Errorf("%s: ok %v (%+v), want %v", name, ok, why, tc.ok)
		}
		if !ok && !signInIs(why.SignIn, SignInNeeded{Org: testOrg, Again: true}) {
			t.Errorf("%s: why %+v, want sign in again with acme", name, why)
		}
	}
}

// A Stops source that can't answer, or none, counts no group grant: a
// write isn't answered, a read shows nothing extra. An account grant
// doesn't ask it.
func TestStopsDownFailsClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	down := errors.New("database down")
	c, _, st := checker(groupAdmin)
	st.err = down
	if ok, why := c.Can(ctx, company(false, acmeSignIn), TightenSettings, testRepo); ok || why.Reason != NotAnswered || !errors.Is(why.Err, down) {
		t.Errorf("write with stops down: ok %v, why %+v; want not answered", ok, why)
	}
	if ok, why := c.Shown(ctx, company(false, acmeSignIn), See, testRepo); ok || why.Reason != NoRole || why.Grant != None {
		t.Errorf("read with stops down: ok %v, why %+v; want refused", ok, why)
	}
	c.Stops = nil
	if ok, why := c.Can(ctx, company(false, acmeSignIn), TightenSettings, testRepo); ok || why.Reason != NotAnswered || !errors.Is(why.Err, ErrNoSource) {
		t.Errorf("write with no stops source: ok %v, why %+v; want not answered", ok, why)
	}
	c, _, st = checker(Grant{Level: testOrg, Role: Admin})
	st.err = down
	if ok, why := c.Can(ctx, company(false, acmeSignIn), TightenSettings, testRepo); !ok || st.calls != 0 {
		t.Errorf("account grant with stops down: ok %v (%+v), stops asked %d times", ok, why, st.calls)
	}
}

// An organization's provider vouches only for its organization: a session
// signed in only through A's provider carries A's account grants, never
// B's; B's count with a code host sign-in or B's own provider in the same
// session.
func TestOrganizationsProviderVouchesOnlyForIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	grants := []Grant{{Level: testOrg, Role: Admin}, {Level: otherOrg, Role: Owner}}
	c, _, _ := checker(grants...)
	onlyA := company(false, acmeSignIn)
	if ok, why := c.Can(ctx, onlyA, TightenSettings, testRepo); !ok || why.Grant != Admin {
		t.Errorf("A's grant through A's provider: ok %v, why %+v", ok, why)
	}
	for _, l := range []Level{otherOrg, otherRep} {
		for _, a := range []Action{See, TightenSettings, Connect, GrantAdmins} {
			if a == GrantAdmins && l.Kind == Repository {
				continue
			}
			ok, why := c.Can(ctx, onlyA, a, l)
			if ok || why.Reason != NoRole || why.Grant != None || !signInIs(why.SignIn, SignInNeeded{Org: otherOrg}) {
				t.Errorf("%v at %s through A's provider alone: ok %v, why %+v; want refused, sign in with beta", a, l.Name, ok, why)
			}
			if got, want := why.SignInWords("the code host"), "Sign in with your company (beta) to do this."; got != want {
				t.Errorf("words %q, want %q", got, want)
			}
		}
	}
	bSignIn := SignIn{Provider: "idp-beta", Org: otherOrg, Tenant: "t-beta", At: t0}
	for name, who := range map[string]Who{
		"with a code host sign-in": company(true, acmeSignIn),
		"with B's own provider":    company(false, acmeSignIn, bSignIn),
		"today's session":          person,
	} {
		if ok, why := c.Can(ctx, who, GrantAdmins, otherOrg); !ok || why.Grant != Owner {
			t.Errorf("B's grant %s: ok %v, why %+v", name, ok, why)
		}
	}
	// A server-level method vouches for no organization.
	server := SignIn{Provider: "idp-server", Tenant: "t", At: t0}
	if ok, why := c.Can(ctx, company(false, server), See, testRepo); ok {
		t.Errorf("a server-level sign-in alone: ok %v, why %+v", ok, why)
	}
}

// A session without a code host sign-in has no code host role (the source
// isn't asked), so code host actions need that sign-in in this session; with
// it they work as today.
func TestCodeHostActionsNeedTheCodeHostSignInHere(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	src := &roleAt{roles: map[Kind]Role{Repository: Admin, Organization: Owner}}
	c := Checker{Roles: src, Grants: &fakeGrants{grants: []Grant{{Level: testOrg, Role: Owner}}}, Stops: &fakeStops{}, Now: fakeNow}
	for _, who := range []Who{company(false, acmeSignIn), company(false), {Login: "ana", AccountID: 7, Via: ViaAgentKey, Session: &Session{}}} {
		for _, a := range []Action{Work, EditSettings, ChangeConnection} {
			ok, why := c.Can(ctx, who, a, testRepo)
			if ok || why.Reason != NoRole || !signInIs(why.SignIn, SignInNeeded{CodeHost: true}) {
				t.Errorf("%v from %+v: ok %v, why %+v; want refused, sign in with the code host", a, who.Session, ok, why)
			}
			if got, want := why.SignInWords("the code host"), "Sign in with the code host to do this."; got != want {
				t.Errorf("words %q, want %q", got, want)
			}
		}
		if r, err := c.Role(ctx, who, testRepo, true); r != None || err != nil {
			t.Errorf("Role from %+v = %v, %v; want none", who.Session, r, err)
		}
	}
	if len(src.asked) != 0 {
		t.Errorf("code host asked %d times without its sign-in", len(src.asked))
	}
	for _, who := range []Who{company(true, acmeSignIn), person, {Login: "ana", AccountID: 7, Via: ViaAgentKey}} {
		if ok, why := c.Can(ctx, who, EditSettings, testRepo); !ok || why.Grant != None {
			t.Errorf("edit settings as a code host admin from %+v: ok %v, why %+v", who.Session, ok, why)
		}
	}
	if (Why{SignIn: SignInNeeded{CodeHost: true}}).SignInWords("") == "" || (Why{}).SignInWords("the code host") != "" {
		t.Error("words for a code host sign-in without its name, or for none")
	}
}

// "Require this sign-in": a role from an account grant at an organization
// that requires its provider counts only with a sign-in through it in this
// session; group grants have it already; code host roles are unchanged.
// A Requires source that can't answer counts as required.
func TestRequiredSignIn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	down := errors.New("settings down")
	for name, tc := range map[string]struct {
		req  *fakeRequires
		who  Who
		ok   bool
		why  Reason
		sign SignInNeeded
	}{
		"required, code host sign-in only":      {&fakeRequires{required: true}, person, false, NoRole, SignInNeeded{Org: testOrg}},
		"required, with the provider's sign-in": {&fakeRequires{required: true}, company(true, acmeSignIn), true, Allowed, SignInNeeded{}},
		"not required":                          {&fakeRequires{}, person, true, Allowed, SignInNeeded{}},
		"can't tell, code host sign-in only":    {&fakeRequires{err: down}, person, false, NotAnswered, SignInNeeded{Org: testOrg}},
		"can't tell, with the provider's":       {&fakeRequires{err: down}, company(false, acmeSignIn), true, Allowed, SignInNeeded{}},
	} {
		c, _, _ := checker(Grant{Level: testProject.plain(), Role: Admin})
		c.Requires = tc.req
		ok, why := c.Can(ctx, tc.who, TightenSettings, testRepo)
		if ok != tc.ok || why.Reason != tc.why || !signInIs(why.SignIn, tc.sign) {
			t.Errorf("%s: ok %v, why %+v; want %v, %v, %+v", name, ok, why, tc.ok, tc.why, tc.sign)
		}
		if len(tc.req.asked) > 0 && !same(tc.req.asked[0], testOrg) {
			t.Errorf("%s: asked about %+v, want the organization", name, tc.req.asked)
		}
	}
	// A read with an unreadable answer shows no grant role.
	c, _, _ := checker(Grant{Level: testOrg, Role: Admin})
	c.Requires = &fakeRequires{err: down}
	if ok, why := c.Shown(ctx, person, See, testRepo); ok || why.Reason != NoRole {
		t.Errorf("read, can't tell: ok %v, why %+v", ok, why)
	}
	// Group grants come with the provider's sign-in.
	c, _, _ = checker(groupAdmin)
	c.Requires = &fakeRequires{required: true}
	if ok, why := c.Can(ctx, company(false, acmeSignIn), TightenSettings, testRepo); !ok {
		t.Errorf("group grant where required: ok %v, why %+v", ok, why)
	}
	// Code host roles don't need it.
	c = Checker{Roles: &roleAt{roles: map[Kind]Role{Repository: Admin}}, Grants: &fakeGrants{}, Requires: &fakeRequires{required: true}}
	if ok, why := c.Can(ctx, person, EditSettings, testRepo); !ok {
		t.Errorf("code host admin where required: ok %v, why %+v", ok, why)
	}
}

// signInIs is whether got names the same sign-in as want.
func signInIs(got, want SignInNeeded) bool {
	return got.Again == want.Again && got.CodeHost == want.CodeHost && got.Org.Kind == want.Org.Kind &&
		(want.Org.Kind == 0 || same(got.Org, want.Org) && got.Org.Name == want.Org.Name)
}
