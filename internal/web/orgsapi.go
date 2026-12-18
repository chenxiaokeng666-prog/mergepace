package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mergepace/mergepace/internal/access"
	"github.com/mergepace/mergepace/internal/levels"
	"github.com/mergepace/mergepace/internal/orgs"
	"github.com/mergepace/mergepace/internal/store"
)

// The organizations API (docs/design/orgs/README.md, "Server file, API and
// MCP"; #5558):
//
//   - GET /api/v1/orgs: the organizations the caller can see;
//   - GET /api/v1/orgs/{slug}: one organization's name, slug, linked code
//     accounts and projects;
//   - GET|PUT|DELETE /api/v1/orgs/{slug}/settings/{setting}, POST
//     …/lock/preview, PUT …/lock and PUT …/restore: one setting at the
//     organization's level, with the same bodies, answers and checks as
//     /api/v1/levels/settings/{setting}?org={owner} had (levels.go). The
//     slug is turned into the login of one of the organization's code
//     accounts the person can see, as the organization's pages do
//     (orgAnchor), and that level is read as ?org= is (readOrgLevel).
//
// An organization with no code account linked has no level to read: its
// members (orgPageRole, as its page checks) get its name and slug with no
// code accounts and no projects, and it is listed for them; anyone else
// gets not found, as for one that doesn't exist (#5781).
//
// The old ?org={owner} routes (orgMoved): only GET answers 308 to the new
// route, until orgRoutesMovedUntil; PUT, DELETE and POST are refused with
// a sentence naming the new route. An owner whose code account is in no
// organization is answered 404, "Link it to an organization first."
//
// Like the settings API, these are for people: an access key is refused
// (an agent reads its own repository's settings, ?repo=).

// orgRoutesMovedUntil is when the old ?org= GET stops redirecting: 90 days
// from the release that moved the routes (#5558). After it, a GET there
// is refused as a change is.
var orgRoutesMovedUntil = time.Date(2027, 3, 3, 0, 0, 0, 0, time.UTC)

// orgsListOwners bounds the code accounts GET /api/v1/orgs looks through,
// from the repositories the person can open: each may read the code host
// once (levelsRepo, kept for levelsOwnerFor).
const orgsListOwners = 50

// orgsListNoCode bounds the organizations with no code account GET
// /api/v1/orgs lists (the ones the person made; the server's cap on
// organizations one person may make is usually lower).
const orgsListNoCode = 50

// orgsMadeStore lists the organizations a person made that have no code
// account linked (*store.DB is one; asked of the store orgsStoreOf
// finds).
type orgsMadeStore interface {
	OrgsMadeWithNoAccount(ctx context.Context, madeBy string, limit int) ([]orgs.Org, error)
}

var _ orgsMadeStore = (*store.DB)(nil)

// Sentences of the organizations API.
const (
	orgsKeyText     = "Access keys read only their own repository's settings. Use /api/v1/settings?repo={owner}/{name}, or sign in to Mergepace in your browser to see organizations."
	orgsNoStoreText = "Organizations need Mergepace's database, and this server has none for them. Whoever runs it sets DATABASE_URL."
	orgsQueryText   = "The address already names the organization: leave out ?org=, ?project= and ?repo=."
)

// orgMissingText is the answer for an organization the caller can't see,
// the same as for one that doesn't exist.
func orgMissingText(slug string) string {
	return "Mergepace can't find the organization " + slug + " among the ones you can see. Check the name."
}

// orgUnlinkedText is the answer for an old ?org= route whose code account
// is in no organization.
func orgUnlinkedText(owner string) string {
	return owner + " isn't in an organization in Mergepace. Link it to an organization first."
}

// orgMovedText is the answer to a call of an old ?org= route: the method
// and address to use instead.
func orgMovedText(method, to string) string {
	return "Organization settings moved: send this " + method + " to " + to + " instead."
}

// orgsAPIRoutes adds the organizations API (from levelsRoutes).
func (s *Server) orgsAPIRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/orgs", s.levelsGate(false, s.apiOrgs))
	mux.Handle("GET /api/v1/orgs/{slug}", s.levelsGate(false, s.apiOrgRoute))
	for _, rt := range levelSettingRoutes {
		mux.Handle(rt.method+" /api/v1/orgs/{slug}/settings/{setting}"+rt.tail, s.levelsGate(rt.write, s.orgLevel(rt.handler(s))))
	}
}

// orgLevel reads the level of the organization the path's {slug} names
// for h: the slug is turned into ?org={login} of one of its code accounts
// the person can see (orgBySlug), then the level is read as the old
// route's was (readLevelCall), with every check it makes.
func (s *Server) orgLevel(h func(http.ResponseWriter, *http.Request, *levelCall)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r2, ok := s.orgBySlug(w, r)
		if !ok {
			return
		}
		c, ok := s.readLevelCall(w, r2)
		if ok {
			h(w, r2, c)
		}
	}
}

// apiOrgRoute is GET /api/v1/orgs/{slug}: an organization with no code
// account is answered for its members (apiNoCodeOrg), any other is read
// as its settings are (orgLevel) and answered by apiOrg.
func (s *Server) apiOrgRoute(w http.ResponseWriter, r *http.Request) {
	o, svc, ok := s.orgOfSlug(w, r)
	if !ok || s.apiNoCodeOrg(w, r, svc, o) {
		return
	}
	r2, ok := s.orgAnchored(w, r, svc, o)
	if !ok {
		return
	}
	c, ok := s.readLevelCall(w, r2)
	if ok {
		s.apiOrg(w, r2, c)
	}
}

// apiNoCodeOrg answers GET /api/v1/orgs/{slug} for o when no code account
// is linked to it (done true): its name and slug, with no code accounts
// and no projects, to someone with a role there as its page checks
// (orgPageRole with no level: its maker), not found to anyone else. A
// read that fails is answered too. With a code account linked it answers
// nothing (done false).
func (s *Server) apiNoCodeOrg(w http.ResponseWriter, r *http.Request, svc orgs.Service, o orgs.Org) (done bool) {
	ctx, cancel := context.WithTimeout(r.Context(), pageWait(heldSaveWait))
	defer cancel()
	accounts, err := svc.Accounts(ctx, o.ID)
	if err != nil {
		s.Log.Warn("organizations API: couldn't list the organization's code accounts", "err", err)
		w.Header().Set("Retry-After", "60")
		writeProblem(w, http.StatusServiceUnavailable, levelReadFailedText, nil)
		return true
	}
	if len(accounts) > 0 {
		return false
	}
	if s.orgPageRole(ctx, r, nil, &levelOrg{org: o, svc: svc}, false) == access.None {
		writeProblem(w, http.StatusNotFound, orgMissingText(r.PathValue("slug")), nil)
		return true
	}
	writeJSON(w, http.StatusOK, orgDetailOut{orgOut: orgOutOf(o), CodeAccounts: []orgAccountOut{}, Projects: []orgProjectOut{}})
	return true
}

// orgBySlug finds the organization the path's {slug} names and the login
// of one of its code accounts the person on r can see, and answers r
// with ?org= set to it and the organization in its context (orgAtKey).
// It answers the call itself (ok false) when there's none: an
// organization the person can't see is answered as one that doesn't
// exist.
func (s *Server) orgBySlug(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
	o, svc, ok := s.orgOfSlug(w, r)
	if !ok {
		return nil, false
	}
	return s.orgAnchored(w, r, svc, o)
}

// orgOfSlug is the organization the path's {slug} names, after the
// checks every organization route makes (no access key, the database,
// no level in the query). It answers the call itself (ok false) when
// there's none or a check refuses.
func (s *Server) orgOfSlug(w http.ResponseWriter, r *http.Request) (orgs.Org, orgs.Service, bool) {
	if agentCall(r) {
		writeProblem(w, http.StatusForbidden, orgsKeyText, nil)
		return orgs.Org{}, orgs.Service{}, false
	}
	db, ok := s.levelsReady(w, r.Context())
	if !ok {
		return orgs.Org{}, orgs.Service{}, false
	}
	q := r.URL.Query()
	for _, k := range []levels.Kind{levels.Org, levels.Project, levels.Repo} {
		if q.Has(string(k)) {
			writeProblem(w, http.StatusBadRequest, orgsQueryText, nil)
			return orgs.Org{}, orgs.Service{}, false
		}
	}
	ostore, ok := orgsStoreOf(db)
	if !ok {
		writeProblem(w, http.StatusServiceUnavailable, orgsNoStoreText, nil)
		return orgs.Org{}, orgs.Service{}, false
	}
	slug := strings.ToLower(r.PathValue("slug"))
	missing := func() (orgs.Org, orgs.Service, bool) {
		writeProblem(w, http.StatusNotFound, orgMissingText(r.PathValue("slug")), nil)
		return orgs.Org{}, orgs.Service{}, false
	}
	if orgs.CheckSlug(slug) != nil {
		return missing()
	}
	ctx, cancel := context.WithTimeout(r.Context(), pageWait(heldSaveWait))
	defer cancel()
	svc := orgs.Service{Store: ostore, Now: s.Now}
	o, _, err := svc.BySlug(ctx, slug)
	if errors.Is(err, orgs.ErrNotFound) {
		return missing()
	}
	if err != nil {
		s.Log.Warn("organizations API: couldn't read the organization", "err", err)
		w.Header().Set("Retry-After", "60")
		writeProblem(w, http.StatusServiceUnavailable, levelReadFailedText, nil)
		return orgs.Org{}, orgs.Service{}, false
	}
	return o, svc, true
}

// orgAnchored answers r with ?org= set to the login of one of o's code
// accounts the person on r can see, and o in its context (orgAtKey). It
// answers the call itself (ok false) when there's none: an organization
// the person can't see is answered as one that doesn't exist.
func (s *Server) orgAnchored(w http.ResponseWriter, r *http.Request, svc orgs.Service, o orgs.Org) (*http.Request, bool) {
	ctx, cancel := context.WithTimeout(r.Context(), pageWait(heldSaveWait))
	defer cancel()
	login := ""
	if u := s.companyUser(r); u != nil {
		for _, a := range s.companyAccounts(ctx, svc, u, o.ID) {
			if a.Login != "" {
				login = a.Login
				break
			}
		}
	} else {
		login = s.orgAnchor(r, svc, o)
	}
	if login == "" {
		writeProblem(w, http.StatusNotFound, orgMissingText(r.PathValue("slug")), nil)
		return nil, false
	}
	q := r.URL.Query()
	q.Set(string(levels.Org), login)
	r2 := r.Clone(context.WithValue(r.Context(), orgAtKey{}, o))
	r2.URL.RawQuery = q.Encode()
	return r2, true
}

// orgAt is the organization orgBySlug (or orgAddress) found for r.
func orgAt(r *http.Request) (orgs.Org, bool) {
	o, ok := r.Context().Value(orgAtKey{}).(orgs.Org)
	return o, ok
}

// orgOut is an organization in an answer.
type orgOut struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Slug string `json:"slug"`
	// Settings is the address of its settings, with {setting} to fill.
	Settings string `json:"settings"`
}

func orgOutOf(o orgs.Org) orgOut {
	return orgOut{ID: o.ID, Name: o.Name, Slug: o.Slug, Settings: "/api/v1/orgs/" + url.PathEscape(o.Slug) + "/settings/{setting}"}
}

// orgAccountOut is a code account linked to an organization: its code
// host (the host's configuration ID) and the owner's login there.
type orgAccountOut struct {
	Host  string `json:"host"`
	Login string `json:"login"`
}

// orgProjectOut is a project of an organization.
type orgProjectOut struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// orgDetailOut is GET /api/v1/orgs/{slug}'s answer.
type orgDetailOut struct {
	orgOut
	CodeAccounts []orgAccountOut `json:"code_accounts"`
	Projects     []orgProjectOut `json:"projects"`
	// More: the organization has more code accounts than maxOrgListed,
	// so projects lists those of the first maxOrgListed only.
	More bool `json:"more,omitempty"`
}

// apiOrg is GET /api/v1/orgs/{slug}: the organization's name, slug,
// linked code accounts and projects, once its level was read for the
// person (orgLevel: the same check as its settings).
func (s *Server) apiOrg(w http.ResponseWriter, r *http.Request, c *levelCall) {
	o, ok := orgAt(r)
	ostore, ok2 := orgsStoreOf(c.db)
	if !ok || !ok2 {
		writeProblem(w, http.StatusNotFound, orgMissingText(r.PathValue("slug")), nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), pageWait(heldSaveWait))
	defer cancel()
	failed := func(err error) {
		s.Log.Warn("organizations API: couldn't read the organization", "err", err)
		w.Header().Set("Retry-After", "60")
		writeProblem(w, http.StatusServiceUnavailable, levelReadFailedText, nil)
	}
	svc := orgs.Service{Store: ostore, Now: s.Now}
	accounts, err := svc.Accounts(ctx, o.ID)
	if err != nil {
		failed(err)
		return
	}
	out := orgDetailOut{orgOut: orgOutOf(o), CodeAccounts: []orgAccountOut{}, Projects: []orgProjectOut{}, More: len(accounts) > maxOrgListed}
	for _, a := range accounts {
		out.CodeAccounts = append(out.CodeAccounts, orgAccountOut{Host: a.Host, Login: a.Login})
	}
	if pdb, ok := projectsStoreOf(c.db); ok {
		for i, a := range accounts {
			if i >= maxOrgListed {
				break
			}
			list, err := pdb.Projects(ctx, a.Host, a.OwnerID)
			if err != nil {
				failed(err)
				return
			}
			for _, p := range list {
				out.Projects = append(out.Projects, orgProjectOut{ID: p.ID, Name: p.Name})
			}
		}
	}
	slices.SortStableFunc(out.Projects, func(a, b orgProjectOut) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	writeJSON(w, http.StatusOK, out)
}

// orgsOut is GET /api/v1/orgs's answer.
type orgsOut struct {
	Orgs []orgOut `json:"orgs"`
	// More: the person can open repositories of more code accounts than
	// one answer looks through (orgsListOwners); open an organization by
	// its slug to see it.
	More bool `json:"more,omitempty"`
}

// apiOrgs is GET /api/v1/orgs: the organizations the person can see:
// those linked to the code accounts of the repositories they can open
// (as readOrgLevel finds them), or, signed in only with a company, those
// its sign-ins vouch for whose level shows to them (readCompanyOrgLevel).
func (s *Server) apiOrgs(w http.ResponseWriter, r *http.Request) {
	if agentCall(r) {
		writeProblem(w, http.StatusForbidden, orgsKeyText, nil)
		return
	}
	db, ok := s.levelsReady(w, r.Context())
	if !ok {
		return
	}
	ostore, ok := orgsStoreOf(db)
	if !ok {
		writeProblem(w, http.StatusServiceUnavailable, orgsNoStoreText, nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), pageWait(levelsReadWait))
	defer cancel()
	svc := orgs.Service{Store: ostore, Now: s.Now}
	out := orgsOut{Orgs: []orgOut{}}
	seen := map[string]bool{}
	add := func(o orgs.Org) {
		if !seen[o.ID] {
			seen[o.ID] = true
			out.Orgs = append(out.Orgs, orgOutOf(o))
		}
	}
	if u := s.companyUser(r); u != nil {
		odb, ok := ownerStoreOf(db)
		for i, si := range u.Session.SignIns {
			if !ok || i >= access.MaxSignIns {
				break
			}
			if si.Org.ID == "" || seen[si.Org.ID] {
				continue
			}
			o, err := svc.ByID(ctx, si.Org.ID)
			if err != nil {
				continue
			}
			for _, a := range s.companyAccounts(ctx, svc, u, o.ID) {
				if a.Login == "" {
					continue
				}
				if s.readCompanyOrgLevel(ctx, r, &levelCall{db: db}, u, odb, a.Login) == nil {
					add(o)
				}
				break
			}
		}
	} else {
		if s.noRepoList() {
			writeProblem(w, http.StatusServiceUnavailable, levelsNoReposText, nil)
			return
		}
		// One repository per code account, in the order the person's
		// list has them.
		var firsts []string
		owners := map[string]bool{}
		for _, repo := range s.levelRepos(r, s.myRepos(r)) {
			owner, _, _ := strings.Cut(repo, "/")
			if k := strings.ToLower(owner); !owners[k] {
				owners[k] = true
				firsts = append(firsts, repo)
			}
		}
		if len(firsts) > orgsListOwners {
			firsts, out.More = firsts[:orgsListOwners], true
		}
		for _, repo := range firsts {
			sr, err := s.levelsRepo(ctx, repo, s.readRepoID(ctx, repo))
			if err != nil {
				continue
			}
			o, linked, err := svc.ForRepo(ctx, sr.Host, sr.OwnerID)
			if err != nil {
				s.Log.Warn("organizations API: couldn't read a code account's organization", "err", err)
				w.Header().Set("Retry-After", "60")
				writeProblem(w, http.StatusServiceUnavailable, levelReadFailedText, nil)
				return
			}
			if linked {
				add(o)
			}
		}
		// The organizations with no code account the person is a member
		// of: those they made (orgPageRole with no level), which no code
		// account above leads to.
		if u := s.orgRoleUser(r, false); u != nil {
			if lister, ok := ostore.(orgsMadeStore); ok {
				list, err := lister.OrgsMadeWithNoAccount(ctx, strconv.FormatInt(u.ID, 10), orgsListNoCode+1)
				if err != nil {
					s.Log.Warn("organizations API: couldn't list the organizations made with no code account", "err", err)
					w.Header().Set("Retry-After", "60")
					writeProblem(w, http.StatusServiceUnavailable, levelReadFailedText, nil)
					return
				}
				if len(list) > orgsListNoCode {
					list, out.More = list[:orgsListNoCode], true
				}
				for _, o := range list {
					if s.orgPageRole(ctx, r, nil, &levelOrg{org: o, svc: svc}, false) != access.None {
						add(o)
					}
				}
			}
		}
	}
	slices.SortStableFunc(out.Orgs, func(a, b orgOut) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	writeJSON(w, http.StatusOK, out)
}

// orgMoved wraps an old /api/v1/levels/settings route: called with
// ?org={owner}, once the level was read with today's checks, only GET
// answers 308 to the organization's route (until orgRoutesMovedUntil);
// any other method, or GET after it, is refused naming the new route. An
// owner in no organization is answered 404. ?project= and ?repo= go on to
// h as before. On a server whose store keeps no organizations (none to
// move to) the old route goes on as before, as the pages do
// (levelOrgOf).
func (s *Server) orgMoved(h func(http.ResponseWriter, *http.Request, *levelCall)) func(http.ResponseWriter, *http.Request, *levelCall) {
	return func(w http.ResponseWriter, r *http.Request, c *levelCall) {
		ostore, ok := orgsStoreOf(c.db)
		if c.ref.Kind != levels.Org || !ok {
			h(w, r, c)
			return
		}
		svc := orgs.Service{Store: ostore, Now: s.Now}
		o, linked, err := svc.ForRepo(r.Context(), c.orgHost, c.orgOwnerID)
		if err != nil {
			s.Log.Warn("settings API: couldn't read the organization", "err", err)
			w.Header().Set("Retry-After", "60")
			writeProblem(w, http.StatusServiceUnavailable, levelReadFailedText, nil)
			return
		}
		if !linked {
			writeProblem(w, http.StatusNotFound, orgUnlinkedText(c.target.Owner), nil)
			return
		}
		setting := r.PathValue("setting")
		tail := strings.TrimPrefix(r.URL.Path, "/api/v1/levels/settings/"+setting)
		q := r.URL.Query()
		q.Del(string(levels.Org))
		to := "/api/v1/orgs/" + url.PathEscape(o.Slug) + "/settings/" + url.PathEscape(setting) + tail
		if len(q) > 0 {
			to += "?" + q.Encode()
		}
		if (r.Method == http.MethodGet || r.Method == http.MethodHead) && s.now().Before(orgRoutesMovedUntil) {
			w.Header().Set("Location", to)
			writeProblem(w, http.StatusPermanentRedirect, orgMovedText(r.Method, to), map[string]any{"location": to})
			return
		}
		writeProblem(w, http.StatusGone, orgMovedText(r.Method, to), map[string]any{"location": to})
	}
}
