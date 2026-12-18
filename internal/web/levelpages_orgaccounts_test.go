package web

import (
	"context"
	"fmt"
	"html"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/levels"
	"github.com/mergepace/mergepace/internal/mergerule"
	"github.com/mergepace/mergepace/internal/orgs"
	"github.com/mergepace/mergepace/internal/store"
)

// orgPageStore is organizations made in Mergepace for the organization's
// page (#5094), kept in memory as store.DB keeps them.
type orgPageStore struct {
	mu      sync.Mutex
	orgs    map[string]orgs.Org
	links   map[orgs.Account]string // code account (host, ID) → organization ID
	logins  map[orgs.Account]string
	old     map[string]string // old slug → organization ID
	counts  map[string]int
	deleted []string
	// unlinked is the audit list OrgUnlinked answers, by organization ID.
	unlinked map[string][]orgs.Unlinked
	// makeErr is what MakeOrg answers when set (the daily cap).
	makeErr error
}

func (f *orgPageStore) OrgUnlinked(_ context.Context, id string, since time.Time) ([]orgs.Unlinked, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []orgs.Unlinked
	for _, u := range f.unlinked[id] {
		if !u.At.Before(since) {
			out = append(out, u)
		}
	}
	return out, nil
}

func newOrgPageStore() *orgPageStore {
	return &orgPageStore{orgs: map[string]orgs.Org{}, links: map[orgs.Account]string{}, logins: map[orgs.Account]string{}, old: map[string]string{}, counts: map[string]int{}}
}

// add makes the organization with these code accounts linked.
func (f *orgPageStore) add(o orgs.Org, accounts ...orgs.Account) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.orgs[o.ID] = o
	for _, a := range accounts {
		f.links[accountKey(a)] = o.ID
		f.logins[accountKey(a)] = a.Login
	}
}

func (f *orgPageStore) linkedTo(host, ownerID string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.links[orgs.Account{Host: host, OwnerID: ownerID}]
}

func (f *orgPageStore) MakeOrg(_ context.Context, name, slug string, by orgs.Person) (orgs.Org, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.makeErr != nil {
		return orgs.Org{}, f.makeErr
	}
	for _, x := range f.orgs {
		if strings.EqualFold(x.Name, name) {
			return orgs.Org{}, orgs.ErrNameTaken
		}
		if x.Slug == slug {
			return orgs.Org{}, orgs.ErrSlugTaken
		}
	}
	o := orgs.Org{ID: fmt.Sprintf("0192f0a0-0000-7000-8000-%012d", 900+len(f.orgs)), Name: name, Slug: slug, MadeBy: by}
	f.orgs[o.ID] = o
	return o, nil
}

func (f *orgPageStore) RenameOrg(_ context.Context, id, name, slug string, _ orgs.Person, _ time.Time) (orgs.Org, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.orgs[id]
	if !ok {
		return orgs.Org{}, orgs.ErrNotFound
	}
	for _, x := range f.orgs {
		if x.ID != id && strings.EqualFold(x.Name, name) {
			return orgs.Org{}, orgs.ErrNameTaken
		}
		if x.ID != id && x.Slug == slug {
			return orgs.Org{}, orgs.ErrSlugTaken
		}
	}
	if slug != o.Slug {
		f.old[o.Slug] = id
	}
	o.Name, o.Slug = name, slug
	f.orgs[id] = o
	return o, nil
}

func (f *orgPageStore) LinkOrg(_ context.Context, id string, a orgs.Account, _ orgs.Person) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if held, ok := f.links[accountKey(a)]; ok {
		if held == id {
			return nil
		}
		return orgs.ErrLinkedElsewhere
	}
	f.links[accountKey(a)] = id
	f.logins[accountKey(a)] = a.Login
	return nil
}

func (f *orgPageStore) UnlinkOrg(_ context.Context, id string, a orgs.Account, _ orgs.Person) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.links[accountKey(a)] != id {
		return orgs.ErrNotLinked
	}
	delete(f.links, accountKey(a))
	return nil
}

func (f *orgPageStore) DeleteOrg(context.Context, string, orgs.Person) error { return errNotInFake }

func (f *orgPageStore) OrgByID(_ context.Context, id string) (orgs.Org, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.orgs[id]
	if !ok {
		return orgs.Org{}, orgs.ErrNotFound
	}
	return o, nil
}

func (f *orgPageStore) OrgBySlug(_ context.Context, slug string, _ time.Time) (orgs.Org, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, o := range f.orgs {
		if o.Slug == slug {
			return o, false, nil
		}
	}
	if o, ok := f.orgs[f.old[slug]]; ok {
		return o, true, nil
	}
	return orgs.Org{}, false, orgs.ErrNotFound
}

func (f *orgPageStore) OrgOfAccount(_ context.Context, host, ownerID string) (orgs.Org, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.orgs[f.links[orgs.Account{Host: host, OwnerID: ownerID}]]
	return o, ok, nil
}

func (f *orgPageStore) OrgAccounts(_ context.Context, id string) ([]orgs.Account, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []orgs.Account
	for a, held := range f.links {
		if held == id {
			out = append(out, orgs.Account{Host: a.Host, OwnerID: a.OwnerID, Login: f.logins[a]})
		}
	}
	slices.SortFunc(out, func(x, y orgs.Account) int { return strings.Compare(x.Host+x.OwnerID, y.Host+y.OwnerID) })
	return out, nil
}

func (f *orgPageStore) OrgProjectRepoCounts(_ context.Context, _ string) (map[string]int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return maps.Clone(f.counts), nil
}

func (f *orgPageStore) DeleteOrgWithData(_ context.Context, id string, _ orgs.Person, _ time.Time) ([]store.OrgAccountDelete, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var asked []store.OrgAccountDelete
	for a, held := range f.links {
		if held == id {
			asked = append(asked, store.OrgAccountDelete{Account: a, Org: f.logins[a]})
			delete(f.links, a)
		}
	}
	delete(f.orgs, id)
	f.deleted = append(f.deleted, id)
	return asked, nil
}

// orgPageLevels is pageLevels with organizations made in Mergepace.
type orgPageLevels struct {
	*pageLevels
	*orgPageStore
}

// fabrikamID is organization FABRIKAM's ID in the page's tests.
const fabrikamID = "0192f0a0-0000-7000-8000-0000000000a1"

// newOrgPageSite is the organization's page with acme (github.com, 50,
// which octo owns) linked to organization FABRIKAM at /o/fabrikam, made by maker
// (an account ID; "" for none), and the person's repositories repos
// (acme/app and those given; each other owner's code account is
// github.com with the ID from ids).
func newOrgPageSite(t *testing.T, maker string, repos []string, ids map[string]string) (*levelPageSite, *orgPageStore) {
	t.Helper()
	o := newLevelPageSite(t)
	f := newOrgPageStore()
	f.add(orgs.Org{ID: fabrikamID, Name: "FABRIKAM", Slug: "fabrikam", MadeBy: orgs.Person{ID: maker}}, orgs.Account{Host: "github.com", OwnerID: "50", Login: "acme"})
	ol := &orgPageLevels{pageLevels: o.fl, orgPageStore: f}
	o.app.UseLevels(func(context.Context) bool { return true }, func() LevelsStore { return ol })
	all := append([]string{"acme/app"}, repos...)
	o.app.listReposFn = func(context.Context, *http.Request) ([]string, error) { return all, nil }
	o.app.levelsRepoOf = func(_ context.Context, repo string, _ repoIDRead) (store.Repository, error) {
		owner, _, _ := strings.Cut(repo, "/")
		if strings.EqualFold(owner, "acme") {
			return store.Repository{Host: "github.com", OwnerID: "50", RepoID: "9", OwnerLogin: "acme", Name: repo}, nil
		}
		if id, ok := ids[owner]; ok && slices.Contains(all, repo) {
			return store.Repository{Host: "github.com", OwnerID: id, RepoID: "r-" + repo, OwnerLogin: owner, Name: repo}, nil
		}
		return store.Repository{}, store.ErrProjectNotFound
	}
	return o, f
}

// /o/{slug} shows the organization made in Mergepace: its name, the tabs
// in the design's order with Linked, and its links at its slug; its
// code account's login still opens it; an old slug redirects, with the
// tab, for a page, and a slug nobody has is not found.
func TestOrgPageBySlug(t *testing.T) {
	t.Parallel()
	o, f := newOrgPageSite(t, "", nil, nil)
	code, page := o.get("/o/fabrikam")
	if code != http.StatusOK {
		t.Fatalf("/o/fabrikam: %d %s", code, page)
	}
	wantIn(t, "by slug", page, "Organization: FABRIKAM", `href="/o/fabrikam/projects"`, `href="/o/fabrikam/linked"`, `href="/o/fabrikam/people"`, `href="/o/fabrikam/how-much"`, `action="/o/fabrikam/rules"`)
	tabs := regexp.MustCompile(`<a href="/o/fabrikam/([a-z-]+)"[^>]*>(Projects|Linked|People|Rules|How much)</a>`).FindAllStringSubmatch(page, -1)
	var order []string
	for _, m := range tabs {
		order = append(order, m[2])
	}
	if strings.Join(order, " · ") != "Projects · Linked · People · Rules · How much" {
		t.Errorf("tabs: %v", order)
	}
	if code, page := o.get("/o/acme/rules"); code != http.StatusOK || !strings.Contains(page, "Organization: FABRIKAM") || !strings.Contains(page, `href="/o/fabrikam/linked"`) {
		t.Errorf("/o/acme/rules: %d, want the organization's page with its slug's links", code)
	}
	if _, err := f.RenameOrg(context.Background(), fabrikamID, "Fabrikam Inc", "fabrikam-inc", orgs.Person{}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	r := o.signedIn(httptest.NewRequest(http.MethodGet, "/o/fabrikam/how-much?x=1", nil))
	w := httptest.NewRecorder()
	o.h.ServeHTTP(w, r)
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/o/fabrikam-inc/how-much?x=1" {
		t.Errorf("the old slug: %d to %q, want a redirect to /o/fabrikam-inc/how-much?x=1", w.Code, w.Header().Get("Location"))
	}
	if code, page := o.get("/o/fabrikam-inc/how-much"); code != http.StatusOK || !strings.Contains(page, "Organization: Fabrikam Inc") {
		t.Errorf("the new slug: %d", code)
	}
	if code, _ := o.get("/o/nobody"); code != http.StatusNotFound {
		t.Errorf("/o/nobody: %d, want 404", code)
	}
	// Someone who can see none of its repositories isn't told where the
	// old address went.
	o.app.mu.Lock()
	o.app.listReposFn = func(context.Context, *http.Request) ([]string, error) { return []string{"other/x"}, nil }
	o.app.mu.Unlock()
	if code, _ := o.get("/o/fabrikam/how-much"); code != http.StatusNotFound {
		t.Errorf("the old slug, for someone who can't see it: %d, want 404", code)
	}
}

// With two code accounts linked, the page lists the repositories of both
// (Try it offers each), and the person's role through either.
func TestOrgPageSeveralAccounts(t *testing.T) {
	t.Parallel()
	o, f := newOrgPageSite(t, "", []string{"beta/web"}, map[string]string{"beta": "60"})
	f.add(orgs.Org{ID: fabrikamID, Name: "FABRIKAM", Slug: "fabrikam"}, orgs.Account{Host: "github.com", OwnerID: "60", Login: "beta"})
	code, page := o.get("/o/fabrikam/rules")
	if code != http.StatusOK {
		t.Fatalf("%d %s", code, page)
	}
	wantIn(t, "two code accounts", page, "acme/app", "beta/web")
	code, page = o.get("/o/fabrikam/linked")
	if code != http.StatusOK {
		t.Fatalf("linked: %d %s", code, page)
	}
	wantIn(t, "linked", page, "Code and work linked to FABRIKAM", "GitHub organization acme", "GitHub organization beta", "Unlink from FABRIKAM")
}

// The Linked tab lists the code accounts unlinked in the last 30 days: one
// the app was removed from, one a person unlinked; an older one and an
// empty list show nothing.
func TestOrgPageUnlinkedList(t *testing.T) {
	t.Parallel()
	o, f := newOrgPageSite(t, "", nil, nil)
	_, page := o.get("/o/fabrikam/linked")
	if strings.Contains(page, "Unlinked in the last 30 days") {
		t.Errorf("an empty list shows a section")
	}
	now := o.app.Now() // the server's clock, not the wall clock: they drift apart
	f.mu.Lock()
	f.unlinked = map[string][]orgs.Unlinked{fabrikamID: {
		{At: now.Add(-24 * time.Hour), Text: "GitHub organization gone was unlinked on 30 Nov 2026: the app was removed.", ByCodeHost: true},
		{At: now.Add(-48 * time.Hour), Text: "Unlinked beta from organization FABRIKAM."},
		{At: now.Add(-31 * 24 * time.Hour), Text: "GitHub organization ancient was unlinked on 1 Oct 2026: the app was removed.", ByCodeHost: true},
	}}
	f.mu.Unlock()
	_, page = o.get("/o/fabrikam/linked")
	wantIn(t, "unlinked", page, "Unlinked in the last 30 days", "GitHub organization gone was unlinked on 30 Nov 2026: the app was removed.", "Unlinked beta from organization FABRIKAM.", "an owner of that code account and an admin here link it")
	if strings.Contains(page, "ancient") {
		t.Errorf("a code account unlinked over 30 days ago is listed")
	}
}

// Link to FABRIKAM: offered for a code account of the person's repositories
// they own, and linking needs both roles, read fresh; one they don't own
// says whom to ask; one linked to another organization says so (naming
// it to its owners); a code account not among the person's is refused.
func TestOrgPageLink(t *testing.T) {
	t.Parallel()
	o, f := newOrgPageSite(t, "", []string{"beta/web", "gamma/api", "delta/x"}, map[string]string{"beta": "60", "gamma": "70", "delta": "80"})
	o.gh("/orgs/beta/memberships/octo", `{"state":"active","role":"admin","user":{"login":"octo","id":1},"organization":{"login":"beta","id":60}}`)
	o.gh("/orgs/delta/memberships/octo", `{"state":"active","role":"admin","user":{"login":"octo","id":1},"organization":{"login":"delta","id":80}}`)
	f.add(orgs.Org{ID: "0192f0a0-0000-7000-8000-0000000000b2", Name: "Other", Slug: "other"}, orgs.Account{Host: "github.com", OwnerID: "80", Login: "delta"})
	_, page := o.get("/o/fabrikam/linked")
	wantIn(t, "candidates", page, "Link to FABRIKAM", "Linking puts a code account's repositories in FABRIKAM", "To undo it, press Unlink from FABRIKAM above.", "Ask an owner of GitHub organization gamma to link it.", "This code account is linked to organization Other. Unlink it there first.")

	// One they don't own: refused, nothing linked.
	code, page := o.post("/o/fabrikam/linked", form("act", "link", "host", "github.com", "owner_id", "70"))
	if code != http.StatusForbidden || f.linkedTo("github.com", "70") != "" {
		t.Fatalf("linking gamma: %d, linked to %q", code, f.linkedTo("github.com", "70"))
	}
	wantIn(t, "refused", page, "Only an owner of GitHub organization gamma can link it.")
	// Not among the person's code accounts: refused.
	if code, _ := o.post("/o/fabrikam/linked", form("act", "link", "host", "github.com", "owner_id", "999")); code != http.StatusBadRequest || f.linkedTo("github.com", "999") != "" {
		t.Fatalf("linking someone else's: %d", code)
	}
	// Linked elsewhere: refused, naming it to its owner.
	code, page = o.post("/o/fabrikam/linked", form("act", "link", "host", "github.com", "owner_id", "80"))
	if code != http.StatusConflict || f.linkedTo("github.com", "80") == fabrikamID {
		t.Fatalf("linking delta: %d", code)
	}
	wantIn(t, "elsewhere", page, "linked to organization Other")
	// Owner of beta and of acme (so Owner of FABRIKAM): linked.
	code, page = o.post("/o/fabrikam/linked", form("act", "link", "host", "github.com", "owner_id", "60"))
	if code != http.StatusOK || f.linkedTo("github.com", "60") != fabrikamID {
		t.Fatalf("linking beta: %d %s", code, page)
	}
	wantIn(t, "linked", page, "Linked GitHub organization beta to FABRIKAM.")
	// Not an admin of FABRIKAM: no longer owner of acme, the only way in.
	o.role(acmeMember, http.StatusOK)
	o.perm("write")
	f.mu.Lock()
	delete(f.links, orgs.Account{Host: "github.com", OwnerID: "60"})
	f.mu.Unlock()
	code, page = o.post("/o/fabrikam/linked", form("act", "link", "host", "github.com", "owner_id", "60"))
	if code != http.StatusForbidden || f.linkedTo("github.com", "60") != "" {
		t.Fatalf("linking as a member of FABRIKAM: %d", code)
	}
	wantIn(t, "needs admin", page, orgs.ErrLinkNeedsAdmin.Error())
}

// Unlink asks first, with what it does ("Looser:"), then unlinks; the
// last code account's unlink leaves the page; someone who is neither an
// admin of the organization nor an owner of the code account can't.
func TestOrgPageUnlink(t *testing.T) {
	t.Parallel()
	o, f := newOrgPageSite(t, "", []string{"beta/web"}, map[string]string{"beta": "60"})
	f.add(orgs.Org{ID: fabrikamID, Name: "FABRIKAM", Slug: "fabrikam"}, orgs.Account{Host: "github.com", OwnerID: "60", Login: "beta"})
	code, page := o.post("/o/fabrikam/linked", form("act", "unlink", "host", "github.com", "owner_id", "60"))
	if code != http.StatusOK || f.linkedTo("github.com", "60") != fabrikamID {
		t.Fatalf("unlink, not confirmed: %d, linked to %q", code, f.linkedTo("github.com", "60"))
	}
	wantIn(t, "asked", page, "Unlink GitHub organization beta from FABRIKAM?", "Looser: its repositories stop taking the rules and limits of FABRIKAM and its projects", `name="confirm" value="yes"`, "Keep it linked")
	code, page = o.post("/o/fabrikam/linked", form("act", "unlink", "host", "github.com", "owner_id", "60", "confirm", "yes"))
	if code != http.StatusOK || f.linkedTo("github.com", "60") != "" {
		t.Fatalf("unlink: %d, linked to %q", code, f.linkedTo("github.com", "60"))
	}
	wantIn(t, "unlinked", page, "Unlinked GitHub organization beta from FABRIKAM.")
	if code, _ := o.post("/o/fabrikam/linked", form("act", "unlink", "host", "github.com", "owner_id", "60", "confirm", "yes")); code != http.StatusConflict {
		t.Errorf("unlinking again: %d, want 409", code)
	}
	// Neither role: refused.
	o.role(acmeMember, http.StatusOK)
	o.perm("write")
	if code, _ := o.post("/o/fabrikam/linked", form("act", "unlink", "host", "github.com", "owner_id", "50", "confirm", "yes")); code != http.StatusForbidden || f.linkedTo("github.com", "50") != fabrikamID {
		t.Fatalf("unlink by a member: %d", code)
	}
	// Its owner unlinks the last one: back to the home page.
	o.role(acmeAdmin, http.StatusOK)
	code, _ = o.post("/o/fabrikam/linked", form("act", "unlink", "host", "github.com", "owner_id", "50", "confirm", "yes"))
	if code != http.StatusSeeOther || f.linkedTo("github.com", "50") != "" {
		t.Fatalf("unlinking the last: %d", code)
	}
}

// Rename: its Owner changes the name and address in place, and the
// answer goes to the new address; a taken name or a bad address is
// refused with what was typed; someone who isn't its Owner can't.
func TestOrgPageRename(t *testing.T) {
	t.Parallel()
	o, f := newOrgPageSite(t, "", nil, nil)
	f.add(orgs.Org{ID: "0192f0a0-0000-7000-8000-0000000000b2", Name: "Other", Slug: "other"})
	_, page := o.get("/o/fabrikam/people")
	wantIn(t, "owner", page, "Rename", `action="/o/fabrikam/name"`, `value="FABRIKAM"`)

	code, page := o.post("/o/fabrikam/name", form("name", "other", "slug", "x", "tab", "people"))
	if code != http.StatusConflict || !strings.Contains(page, orgs.ErrNameTaken.Error()) || !strings.Contains(page, `value="other"`) {
		t.Fatalf("a taken name: %d", code)
	}
	if code, _ := o.post("/o/fabrikam/name", form("name", "FABRIKAM", "slug", "Not a slug!")); code != http.StatusBadRequest {
		t.Fatalf("a bad address: %d", code)
	}
	r := o.signedIn(httptest.NewRequest(http.MethodPost, "/o/fabrikam/name", strings.NewReader(form("name", "Fabrikam Inc", "slug", "", "tab", "people").Encode())))
	r.Host = "localhost"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	o.h.ServeHTTP(w, r)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/o/fabrikam-inc/people" {
		t.Fatalf("rename: %d to %q", w.Code, w.Header().Get("Location"))
	}
	if got, _ := f.OrgByID(context.Background(), fabrikamID); got.Name != "Fabrikam Inc" || got.Slug != "fabrikam-inc" {
		t.Fatalf("renamed to %+v", got)
	}
	// The old address still leads there.
	if code, page := o.get("/o/fabrikam-inc"); code != http.StatusOK || !strings.Contains(page, "Organization: Fabrikam Inc") {
		t.Errorf("new address: %d", code)
	}

	// Not its Owner: no Rename, and the form is refused.
	m, mf := newOrgPageSite(t, "", nil, nil)
	m.role(acmeMember, http.StatusOK)
	m.perm("write")
	_, page = m.get("/o/fabrikam/rules")
	wantNotIn(t, "member", page, `action="/o/fabrikam/name"`, "Delete organization")
	if code, _ := m.post("/o/fabrikam/name", form("name", "Mine", "slug", "mine")); code != http.StatusForbidden {
		t.Errorf("rename by a member: %d", code)
	}
	if got, _ := mf.OrgByID(context.Background(), fabrikamID); got.Name != "FABRIKAM" {
		t.Errorf("renamed by a member to %q", got.Name)
	}
}

// Delete organization: at the bottom of Rules for its Owner; refused
// without its name typed exactly, or for someone who doesn't own every
// code account linked to it (each one's data is deleted); otherwise the
// organization is deleted and the answer is the home page.
func TestOrgPageDelete(t *testing.T) {
	t.Parallel()
	o, f := newOrgPageSite(t, "1", []string{"beta/web"}, map[string]string{"beta": "60"})
	_, page := o.get("/o/fabrikam/rules")
	wantIn(t, "owner", page, "Delete organization", `action="/o/fabrikam/delete"`, "Type <strong>FABRIKAM</strong> to confirm")

	if code, page := o.post("/o/fabrikam/delete", form("name", "fabrikam")); code != http.StatusBadRequest || !strings.Contains(page, orgDeleteTypeText) || len(f.deleted) != 0 {
		t.Fatalf("the name not typed exactly: %d", code)
	}
	// A code account octo doesn't own linked too: refused.
	f.add(orgs.Org{ID: fabrikamID, Name: "FABRIKAM", Slug: "fabrikam", MadeBy: orgs.Person{ID: "1"}}, orgs.Account{Host: "github.com", OwnerID: "60", Login: "beta"})
	if code, page := o.post("/o/fabrikam/delete", form("name", "FABRIKAM")); code != http.StatusForbidden || !strings.Contains(page, orgDeleteOwnsAllText) || len(f.deleted) != 0 {
		t.Fatalf("not owning every code account: %d", code)
	}
	o.gh("/orgs/beta/memberships/octo", `{"state":"active","role":"admin","user":{"login":"octo","id":1},"organization":{"login":"beta","id":60}}`)
	// Not its Owner (a member of acme, not its maker): refused.
	o2, f2 := newOrgPageSite(t, "", nil, nil)
	o2.role(acmeMember, http.StatusOK)
	o2.perm("write")
	if code, _ := o2.post("/o/fabrikam/delete", form("name", "FABRIKAM")); code != http.StatusForbidden || len(f2.deleted) != 0 {
		t.Fatalf("delete by a member: %d", code)
	}
	code, _ := o.post("/o/fabrikam/delete", form("name", "FABRIKAM"))
	if code != http.StatusSeeOther || len(f.deleted) != 1 || f.deleted[0] != fabrikamID {
		t.Fatalf("delete: %d, deleted %v", code, f.deleted)
	}
	if code, _ := o.get("/o/fabrikam"); code != http.StatusNotFound {
		t.Errorf("after the deletion /o/fabrikam: %d, want 404", code)
	}
}

// One organization, one address: another spelling of the login goes to the
// login's own spelling (query kept), an organization the person can't see
// answers not found for every spelling, and a form is never redirected.
func TestOrgPageOneSpelling(t *testing.T) {
	t.Parallel()
	o := newLevelPageSite(t)
	send := func(method, target string) *httptest.ResponseRecorder {
		r := o.signedIn(httptest.NewRequest(method, target, nil))
		r.Host = "localhost"
		w := httptest.NewRecorder()
		o.h.ServeHTTP(w, r)
		return w
	}
	t.Run("redirects to the login's spelling", func(t *testing.T) {
		for _, tc := range []struct{ from, to string }{
			{"/o/ACME", "/o/acme"},
			{"/o/Acme/rules?change=mode", "/o/acme/rules?change=mode"},
			{"/o/aCME/projects", "/o/acme/projects"},
			{"/o/ACME/how-much", "/o/acme/how-much"},
			{"/o/ACME/settings", "/o/acme/settings"},
			{"/o/ACME/p/abc/rules?x=1", "/o/acme/p/abc/rules?x=1"},
		} {
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				w := send(method, tc.from)
				if w.Code != http.StatusSeeOther || w.Header().Get("Location") != tc.to {
					t.Errorf("%s %s: %d to %q, want 303 to %q", method, tc.from, w.Code, w.Header().Get("Location"), tc.to)
				}
			}
		}
		if code, _ := o.get("/o/acme"); code != http.StatusOK {
			t.Errorf("the login's own spelling: %d, want 200", code)
		}
	})
	t.Run("not one of theirs", func(t *testing.T) {
		for _, target := range []string{"/o/other", "/o/OTHER", "/o/Other/rules", "/o/OTHER/projects?x=1"} {
			if w := send(http.MethodGet, target); w.Code != http.StatusNotFound || w.Header().Get("Location") != "" {
				t.Errorf("GET %s: %d to %q, want 404 and no redirect", target, w.Code, w.Header().Get("Location"))
			}
		}
	})
	t.Run("a form is not redirected", func(t *testing.T) {
		w := send(http.MethodPost, "/o/ACME/rules")
		if w.Header().Get("Location") != "" || w.Code == http.StatusSeeOther {
			t.Errorf("POST /o/ACME/rules: %d to %q, want no redirect", w.Code, w.Header().Get("Location"))
		}
	})
}

// freshID is organization Fresh's ID: made in Mergepace, no code account
// linked yet (#5507).
const freshID = "0192f0a0-0000-7000-8000-0000000000c3"

// An organization with no code account linked yet (#5507) opens at
// /o/{slug} for its maker on Linked, with Link code filled for a code
// account they own; its other tabs say to link a code account first with
// that one button; nothing else under it answers. Its maker renames it,
// links its first code account (the page then reads through it), and an
// organization with a code account still opens on Rules as before.
func TestOrgPageNoCodeAccount(t *testing.T) {
	t.Parallel()
	o, f := newOrgPageSite(t, "", []string{"beta/web"}, map[string]string{"beta": "60"})
	o.gh("/orgs/beta/memberships/octo", `{"state":"active","role":"admin","user":{"login":"octo","id":1},"organization":{"login":"beta","id":60}}`)
	f.add(orgs.Org{ID: freshID, Name: "Fresh", Slug: "fresh", MadeBy: orgs.Person{ID: "1", Login: "octo"}})

	code, page := o.get("/o/fresh")
	if code != http.StatusOK {
		t.Fatalf("/o/fresh: %d %s", code, page)
	}
	wantIn(t, "Linked", page, "Organization: Fresh", "Code and work linked to Fresh", "No code is linked yet.",
		`<a href="/o/fresh/linked" aria-current="page">Linked</a>`, "Link to Fresh", "This code account is linked to organization FABRIKAM.", "Rename", `action="/o/fresh/name"`)
	if !regexp.MustCompile(`<button[^>]*class="[^"]*primary[^"]*"[^>]*aria-label="Link GitHub organization beta to Fresh"|aria-label="Link GitHub organization beta to Fresh"[^>]*class="[^"]*primary`).MatchString(page) {
		t.Errorf("Link to Fresh isn't the filled button:\n%s", page)
	}
	for _, tab := range []string{"rules", "projects", "people", "how-much"} {
		code, page := o.get("/o/fresh/" + tab)
		if code != http.StatusOK {
			t.Fatalf("/o/fresh/%s: %d", tab, code)
		}
		wantIn(t, tab, page, "Link a code account first", noCodeOrgText, `href="/o/fresh/linked"`, "Link code")
		wantNotIn(t, tab, page, "Rules for every repository here", "Try it")
	}
	wantIn(t, "delete", mustGet(t, o, "/o/fresh/rules"), "Delete organization", `action="/o/fresh/delete"`)
	// Nothing that reads or changes settings answers without a code account.
	for _, p := range []string{"/o/fresh/p/0192f0a0-0000-7000-8000-0000000000d4", "/o/fresh/settings"} {
		if code, _ := o.get(p); code != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", p, code)
		}
	}
	for _, p := range []string{"/o/fresh/rules", "/o/fresh/people", "/o/fresh/projects"} {
		if code, _ := o.post(p, form("setting", "mode", "value", "x")); code != http.StatusNotFound {
			t.Errorf("POST %s: %d, want 404", p, code)
		}
	}

	// Linking a code account they don't own is refused; one they own is
	// its first, and the page then reads through it.
	if code, _ := o.post("/o/fresh/linked", form("act", "link", "host", "github.com", "owner_id", "999")); code != http.StatusBadRequest {
		t.Errorf("linking someone else's: %d", code)
	}
	r := o.signedIn(httptest.NewRequest(http.MethodPost, "/o/fresh/linked", strings.NewReader(form("act", "link", "host", "github.com", "owner_id", "60").Encode())))
	r.Host = "localhost"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	o.h.ServeHTTP(w, r)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/o/fresh/linked" || f.linkedTo("github.com", "60") != freshID {
		t.Fatalf("linking beta: %d to %q, linked to %q", w.Code, w.Header().Get("Location"), f.linkedTo("github.com", "60"))
	}
	o.fl.ownerID = "60" // the fake reads beta's level now
	code, page = o.get("/o/fresh/linked")
	if code != http.StatusOK {
		t.Fatalf("after linking: %d", code)
	}
	wantIn(t, "after linking", page, "GitHub organization beta", "Unlink from Fresh")
	wantNotIn(t, "after linking", page, "Link a code account first")

	// One code account: as before, the page opens on Rules.
	o.fl.ownerID = "50"
	code, page = o.get("/o/fabrikam")
	if code != http.StatusOK {
		t.Fatalf("/o/fabrikam: %d", code)
	}
	wantIn(t, "one code account", page, "Rules for every repository here", `<a href="/o/fabrikam/rules" aria-current="page">Rules</a>`)
	wantNotIn(t, "one code account", page, "Link a code account first")
}

// Its maker renames an organization with no code account, and deletes it;
// the old address redirects to the new one.
func TestOrgPageNoCodeAccountRenameDelete(t *testing.T) {
	t.Parallel()
	o, f := newOrgPageSite(t, "", nil, nil)
	f.add(orgs.Org{ID: freshID, Name: "Fresh", Slug: "fresh", MadeBy: orgs.Person{ID: "1", Login: "octo"}})
	r := o.signedIn(httptest.NewRequest(http.MethodPost, "/o/fresh/name", strings.NewReader(form("name", "Fresh Co", "slug", "", "tab", "linked").Encode())))
	r.Host = "localhost"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	o.h.ServeHTTP(w, r)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/o/fresh-co/linked" {
		t.Fatalf("rename: %d to %q", w.Code, w.Header().Get("Location"))
	}
	r = o.signedIn(httptest.NewRequest(http.MethodGet, "/o/fresh/people", nil))
	w = httptest.NewRecorder()
	o.h.ServeHTTP(w, r)
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/o/fresh-co/people" {
		t.Errorf("the old slug: %d to %q", w.Code, w.Header().Get("Location"))
	}
	if code, page := o.post("/o/fresh-co/name", form("name", "FABRIKAM", "slug", "")); code != http.StatusConflict || !strings.Contains(page, orgs.ErrNameTaken.Error()) {
		t.Errorf("a taken name: %d", code)
	}
	if code, page := o.post("/o/fresh-co/delete", form("name", "fresh")); code != http.StatusBadRequest || !strings.Contains(page, orgDeleteTypeText) {
		t.Errorf("the name not typed exactly: %d", code)
	}
	code, _ := o.post("/o/fresh-co/delete", form("name", "Fresh Co"))
	if code != http.StatusSeeOther || !slices.Contains(f.deleted, freshID) {
		t.Fatalf("delete: %d, deleted %v", code, f.deleted)
	}
}

// Nobody but its members sees an organization with no code account: a
// signed-in person who didn't make it, and a signed-out visitor, get the
// same answer as at an address no organization has, and nothing it posts
// changes it (#5507).
func TestOrgPageNoCodeAccountStrangers(t *testing.T) {
	t.Parallel()
	o, f := newOrgPageSite(t, "", []string{"beta/web"}, map[string]string{"beta": "60"})
	o.gh("/orgs/beta/memberships/octo", `{"state":"active","role":"admin","user":{"login":"octo","id":1},"organization":{"login":"beta","id":60}}`)
	// Made by someone else (account 2); octo owns acme, linked to FABRIKAM.
	f.add(orgs.Org{ID: freshID, Name: "Theirs", Slug: "theirs", MadeBy: orgs.Person{ID: "2", Login: "ana"}})
	for _, p := range []string{"/o/theirs", "/o/theirs/linked", "/o/theirs/rules"} {
		code, page := o.get(p)
		nc, _ := o.get(strings.Replace(p, "theirs", "nobody", 1))
		if code != http.StatusNotFound || nc != code || strings.Contains(page, "Theirs") {
			t.Errorf("%s for someone else: %d (an address nobody has: %d)", p, code, nc)
		}
	}
	for _, p := range []string{"/o/theirs/linked", "/o/theirs/name", "/o/theirs/delete"} {
		code, _ := o.post(p, form("act", "link", "host", "github.com", "owner_id", "60", "name", "Theirs", "slug", "mine"))
		if code != http.StatusNotFound {
			t.Errorf("POST %s by someone else: %d, want 404", p, code)
		}
	}
	if f.linkedTo("github.com", "60") != "" || len(f.deleted) != 0 {
		t.Errorf("a stranger changed it: linked to %q, deleted %v", f.linkedTo("github.com", "60"), f.deleted)
	}
	if got, _ := f.OrgByID(context.Background(), freshID); got.Name != "Theirs" {
		t.Errorf("renamed by a stranger to %q", got.Name)
	}
	// Signed out: asked to sign in, exactly as at an address nobody has.
	f.add(orgs.Org{ID: "0192f0a0-0000-7000-8000-0000000000e5", Name: "Mine", Slug: "mine", MadeBy: orgs.Person{ID: "1", Login: "octo"}})
	out := func(p string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, p, nil)
		r.Host = "localhost"
		w := httptest.NewRecorder()
		o.h.ServeHTTP(w, r)
		return w
	}
	for _, p := range []string{"/o/mine", "/o/mine/linked"} {
		w, n := out(p), out(strings.Replace(p, "mine", "nobody", 1))
		if w.Code != n.Code || strings.Replace(w.Header().Get("Location"), "mine", "nobody", 1) != n.Header().Get("Location") || strings.Contains(w.Body.String(), "Mine") {
			t.Errorf("%s signed out: %d %q; an address nobody has: %d %q", p, w.Code, w.Header().Get("Location"), n.Code, n.Header().Get("Location"))
		}
	}
}

// #5782: without sign-in nobody is an organization's maker, so whoever
// may edit repository settings (canEdit) opens one with no code account
// (docs/design/orgs, "Server file"): its pages as for its maker, but
// Delete organization, which needs owners of its code accounts; it is
// renamed and links its first code account. A call with an access key
// still gets not found, and changes nothing.
func TestOrgPageNoCodeAccountWithoutSignIn(t *testing.T) {
	t.Parallel()
	o, f := newOrgPageSite(t, "", []string{"beta/web"}, map[string]string{"beta": "60"})
	o.app.Auth = nil
	f.add(orgs.Org{ID: freshID, Name: "Fresh", Slug: "fresh", MadeBy: orgs.Person{ID: "2", Login: "ana"}})
	send := func(method, target string, v url.Values, key bool) *httptest.ResponseRecorder {
		var body io.Reader
		if v != nil {
			body = strings.NewReader(v.Encode())
		}
		r := httptest.NewRequest(method, target, body)
		r.Host = "localhost"
		if v != nil {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		if key {
			r.Header.Set("Authorization", "Bearer mpa_x")
		}
		w := httptest.NewRecorder()
		o.h.ServeHTTP(w, r)
		return w
	}

	t.Run("an access key", func(t *testing.T) {
		for _, p := range []string{"/o/fresh", "/o/fresh/linked", "/o/fresh/rules"} {
			w, n := send(http.MethodGet, p, nil, true), send(http.MethodGet, strings.Replace(p, "fresh", "nobody", 1), nil, true)
			if w.Code != http.StatusNotFound || n.Code != w.Code || strings.Contains(w.Body.String(), "Fresh") {
				t.Errorf("GET %s with a key: %d (an address nobody has: %d)", p, w.Code, n.Code)
			}
		}
		for _, p := range []string{"/o/fresh/linked", "/o/fresh/name"} {
			v := form("act", "link", "host", "github.com", "owner_id", "60", "name", "Keyed", "slug", "")
			w, n := send(http.MethodPost, p, v, true), send(http.MethodPost, strings.Replace(p, "fresh", "nobody", 1), v, true)
			if w.Code < http.StatusBadRequest || n.Code != w.Code {
				t.Errorf("POST %s with a key: %d (an address nobody has: %d), want refused the same", p, w.Code, n.Code)
			}
		}
		if f.linkedTo("github.com", "60") != "" {
			t.Errorf("a key linked beta to %q", f.linkedTo("github.com", "60"))
		}
		if got, _ := f.OrgByID(context.Background(), freshID); got.Name != "Fresh" {
			t.Errorf("renamed with a key to %q", got.Name)
		}
	})

	w := send(http.MethodGet, "/o/fresh", nil, false)
	page := html.UnescapeString(w.Body.String())
	if w.Code != http.StatusOK {
		t.Fatalf("/o/fresh without sign-in: %d %s", w.Code, page)
	}
	wantIn(t, "Linked", page, "Organization: Fresh", "Code and work linked to Fresh", `<a href="/o/fresh/linked" aria-current="page">Linked</a>`,
		"Link to Fresh", `aria-label="Link GitHub organization beta to Fresh"`, "Rename", `action="/o/fresh/name"`)
	wantNotIn(t, "Linked", page, "Ask an owner of")
	for _, tab := range []string{"rules", "projects", "people", "how-much"} {
		w := send(http.MethodGet, "/o/fresh/"+tab, nil, false)
		page := html.UnescapeString(w.Body.String())
		if w.Code != http.StatusOK {
			t.Fatalf("/o/fresh/%s: %d", tab, w.Code)
		}
		wantIn(t, tab, page, "Link a code account first", noCodeOrgText)
		wantNotIn(t, tab, page, "Rules for every repository here", "Delete organization")
	}
	// Settings stay read-only: nothing that reads or changes them answers.
	for _, p := range []string{"/o/fresh/rules", "/o/fresh/people", "/o/fresh/projects"} {
		if w := send(http.MethodPost, p, form("setting", "mode", "value", "x"), false); w.Code != http.StatusNotFound {
			t.Errorf("POST %s: %d, want 404", p, w.Code)
		}
	}
	if w := send(http.MethodPost, "/o/fresh/delete", form("name", "Fresh"), false); w.Code != http.StatusForbidden || len(f.deleted) != 0 {
		t.Errorf("delete without sign-in: %d, deleted %v", w.Code, f.deleted)
	}

	if w := send(http.MethodPost, "/o/fresh/name", form("name", "Fresh Co", "slug", "", "tab", "linked"), false); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/o/fresh-co/linked" {
		t.Fatalf("rename: %d to %q", w.Code, w.Header().Get("Location"))
	}
	if w := send(http.MethodGet, "/o/fresh/people", nil, false); w.Code != http.StatusFound || w.Header().Get("Location") != "/o/fresh-co/people" {
		t.Errorf("the old slug: %d to %q", w.Code, w.Header().Get("Location"))
	}
	if w := send(http.MethodPost, "/o/fresh-co/linked", form("act", "link", "host", "github.com", "owner_id", "999"), false); w.Code != http.StatusBadRequest {
		t.Errorf("linking a code account not listed: %d", w.Code)
	}
	w = send(http.MethodPost, "/o/fresh-co/linked", form("act", "link", "host", "github.com", "owner_id", "60"), false)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/o/fresh-co/linked" || f.linkedTo("github.com", "60") != freshID {
		t.Fatalf("linking beta: %d to %q, linked to %q", w.Code, w.Header().Get("Location"), f.linkedTo("github.com", "60"))
	}
}

// #5635: the merge rules row says a repository that saves its own rules
// uses those instead, and, while the rules here are the server's built-in
// ones, that where nobody else can approve risky files and open security
// alerts get 1 reviewer agent instead of 1 person (as a repository's Rules
// page says). Rules set at the level drop that second sentence.
func TestOrgPageMergeRowSaysWhichRules(t *testing.T) {
	t.Parallel()
	o := newLevelPageSite(t)
	_, page := o.get("/o/acme/rules")
	row := html.UnescapeString(rowOf(t, page, "row-merge"))
	wantIn(t, "built-in", row, levelMergeOwnHint, levelMergeSoloHint, "Risky files: 1 person approves", "From this server")
	p, _ := mergerule.Preset("people_approve")
	o.fl.put(apiOrg, levels.Merge, levels.Entry{Value: p})
	_, page = o.get("/o/acme/rules")
	row = html.UnescapeString(rowOf(t, page, "row-merge"))
	wantIn(t, "set here", row, levelMergeOwnHint, "Set here")
	wantNotIn(t, "set here", row, levelMergeSoloHint)
}
