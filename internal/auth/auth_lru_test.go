package auth

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// lruGitHub is a fake GitHub for a session's access answers: each
// /repos/owner/name answers 200 when visible says so, 403 with a single
// sign-on header for an owner in sso, and 404 otherwise; it counts the
// calls per repository. The installation list holds listed.
type lruGitHub struct {
	mu      sync.Mutex
	visible map[string]bool
	sso     map[string]bool // owners that want their single sign-on
	listed  []string
	calls   map[string]int
}

func (g *lruGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	switch {
	case r.URL.Path == "/user/installations":
		w.Write([]byte(`{"installations":[{"id":7}]}`))
	case r.URL.Path == "/user/installations/7/repositories":
		var names []string
		for _, n := range g.listed {
			names = append(names, fmt.Sprintf(`{"full_name":%q}`, n))
		}
		fmt.Fprintf(w, `{"repositories":[%s]}`, strings.Join(names, ","))
	case strings.HasPrefix(r.URL.Path, "/repos/"):
		repo := strings.TrimPrefix(r.URL.Path, "/repos/")
		g.calls[repo]++
		owner, _, _ := strings.Cut(repo, "/")
		switch {
		case g.sso[owner]:
			w.Header().Set("X-GitHub-SSO", "required; url=https://github.example/orgs/"+owner+"/sso")
			http.Error(w, "sso", http.StatusForbidden)
		case g.visible[repo]:
			w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	default:
		http.NotFound(w, r)
	}
}

func (g *lruGitHub) callsTo(repo string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.calls[repo]
}

func (g *lruGitHub) set(f func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	f()
}

// lruSessions is one signed-in session on a fake GitHub, with a fake clock
// moved on by advance.
func lruSessions(t *testing.T, g *lruGitHub) (s *Sessions, r *http.Request, advance func(time.Duration)) {
	t.Helper()
	if g.calls == nil {
		g.calls = map[string]int{}
	}
	gh := httptest.NewServer(g)
	t.Cleanup(gh.Close)
	var mu sync.Mutex
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	s, err := New(Config{ClientID: "c", ClientSecret: "s", PublicURL: "http://localhost:8080",
		GitHubURL: "https://github.example", APIURL: gh.URL, HTTP: gh.Client(), Now: clock})
	if err != nil {
		t.Fatal(err)
	}
	s.sessions[testSID] = &session{user: User{ID: 1, Login: "octo"}, token: "t", expires: now.Add(time.Hour)}
	r = httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: "mp_session", Value: testSID})
	return s, r, func(d time.Duration) { mu.Lock(); defer mu.Unlock(); now = now.Add(d) }
}

func mustCanSee(t *testing.T, s *Sessions, r *http.Request, repo string, want bool) {
	t.Helper()
	ok, err := s.CanSee(context.Background(), r, repo)
	if err != nil || ok != want {
		t.Fatalf("CanSee(%s) = %v %v, want %v", repo, ok, err, want)
	}
}

// One organization's answers past maxAccess push out only its own oldest
// ones: another organization's answers are kept, and asked of GitHub no
// more. Before #5591 the whole map emptied when full.
func TestAccessAnswersEvictPerOrganization(t *testing.T) {
	t.Parallel()
	g := &lruGitHub{visible: map[string]bool{"other/app": true}}
	for i := range maxAccess + 50 {
		g.visible[fmt.Sprintf("big/r%03d", i)] = true
	}
	s, r, _ := lruSessions(t, g)
	mustCanSee(t, s, r, "other/app", true)
	mustCanSee(t, s, r, "other/hidden", false)
	for i := range maxAccess + 50 {
		mustCanSee(t, s, r, fmt.Sprintf("big/r%03d", i), true)
	}
	if n := s.sessions[testSID].access.Len(); n != maxAccess {
		t.Fatalf("%d answers kept, want the cap %d", n, maxAccess)
	}
	mustCanSee(t, s, r, "other/app", true)
	mustCanSee(t, s, r, "other/hidden", false)
	if a, b := g.callsTo("other/app"), g.callsTo("other/hidden"); a != 1 || b != 1 {
		t.Fatalf("GitHub asked about the other organization %d and %d times, want once each", a, b)
	}
	// The big organization's oldest answer went: asked again, and the
	// answer is GitHub's, never an "allowed" from the cache.
	g.set(func() { delete(g.visible, "big/r000") })
	mustCanSee(t, s, r, "big/r000", false)
	if n := g.callsTo("big/r000"); n != 2 {
		t.Fatalf("an evicted answer was asked of GitHub %d times in all, want 2", n)
	}
	// ReadToken gives no token for an evicted or refused repository.
	if _, _, ok := s.ReadToken(r, "big/r001"); ok {
		t.Fatal("ReadToken gave a token for an evicted answer")
	}
	if _, _, ok := s.ReadToken(r, "other/app"); !ok {
		t.Fatal("ReadToken gave no token for a kept answer")
	}
}

// An answer older than accessTTL is never used, "can see" or not.
func TestAccessAnswerExpires(t *testing.T) {
	t.Parallel()
	g := &lruGitHub{visible: map[string]bool{"acme/app": true}}
	s, r, advance := lruSessions(t, g)
	mustCanSee(t, s, r, "acme/app", true)
	mustCanSee(t, s, r, "acme/gone", false)
	advance(accessTTL - time.Second)
	mustCanSee(t, s, r, "acme/app", true)
	if _, _, ok := s.ReadToken(r, "acme/app"); !ok {
		t.Fatal("ReadToken: no token for a fresh answer")
	}
	if n := g.callsTo("acme/app"); n != 1 {
		t.Fatalf("a fresh answer asked GitHub again: %d calls", n)
	}
	advance(time.Second)
	if _, _, ok := s.ReadToken(r, "acme/app"); ok {
		t.Fatal("ReadToken used an answer accessTTL old")
	}
	g.set(func() { g.visible = map[string]bool{"acme/gone": true} })
	mustCanSee(t, s, r, "acme/app", false)
	mustCanSee(t, s, r, "acme/gone", true)
	if a, b := g.callsTo("acme/app"), g.callsTo("acme/gone"); a != 2 || b != 2 {
		t.Fatalf("expired answers asked GitHub %d and %d times, want 2 each", a, b)
	}
}

// A repository list fills the answers only while there is room: it never
// pushes out an answer CanSee read itself.
func TestRepoListNeverEvictsCanSeeAnswers(t *testing.T) {
	t.Parallel()
	g := &lruGitHub{visible: map[string]bool{"acme/app": true}}
	for i := range maxAccess + 50 {
		g.listed = append(g.listed, fmt.Sprintf("acme/l%03d", i))
	}
	s, r, _ := lruSessions(t, g)
	mustCanSee(t, s, r, "acme/app", true)
	mustCanSee(t, s, r, "acme/hidden", false)
	if _, err := s.Repos(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if n := s.sessions[testSID].access.Len(); n != maxAccess {
		t.Fatalf("%d answers kept, want the cap %d", n, maxAccess)
	}
	mustCanSee(t, s, r, "acme/app", true)
	mustCanSee(t, s, r, "acme/hidden", false)
	if a, b := g.callsTo("acme/app"), g.callsTo("acme/hidden"); a != 1 || b != 1 {
		t.Fatalf("CanSee's answers were pushed out by a list: %d and %d calls, want 1 each", a, b)
	}
}

// ForgetRepos drops only the "can't see" answers; "can see" ones stay.
func TestForgetReposDropsOnlyRefusals(t *testing.T) {
	t.Parallel()
	g := &lruGitHub{visible: map[string]bool{"acme/app": true, "beta/app": true}}
	s, r, _ := lruSessions(t, g)
	for _, repo := range []string{"acme/app", "beta/app"} {
		mustCanSee(t, s, r, repo, true)
	}
	for _, repo := range []string{"acme/new", "beta/new"} {
		mustCanSee(t, s, r, repo, false)
	}
	g.set(func() { g.visible["acme/new"] = true })
	s.ForgetRepos(r)
	mustCanSee(t, s, r, "acme/app", true)
	mustCanSee(t, s, r, "beta/app", true)
	mustCanSee(t, s, r, "acme/new", true)
	mustCanSee(t, s, r, "beta/new", false)
	for repo, want := range map[string]int{"acme/app": 1, "beta/app": 1, "acme/new": 2, "beta/new": 2} {
		if n := g.callsTo(repo); n != want {
			t.Fatalf("%s asked of GitHub %d times, want %d", repo, n, want)
		}
	}
}

// A newer "can see" answer wins over a kept single sign-on refusal, and the
// refusals are kept per organization too.
func TestNewerCanSeeWinsOverKeptSSO(t *testing.T) {
	t.Parallel()
	g := &lruGitHub{visible: map[string]bool{}, sso: map[string]bool{"acme": true, "big": true}}
	s, r, advance := lruSessions(t, g)
	mustCanSee(t, s, r, "acme/app", false)
	if need, link := s.NeedsSSO(r, "acme/app"); !need || link != "https://github.example/orgs/acme/sso" {
		t.Fatalf("NeedsSSO = %v %q, want the refusal and its link", need, link)
	}
	// Another organization's refusals past the cap keep acme's.
	for i := range maxAccess + 10 {
		mustCanSee(t, s, r, fmt.Sprintf("big/r%03d", i), false)
	}
	if n := s.sessions[testSID].sso.Len(); n != maxAccess {
		t.Fatalf("%d refusals kept, want the cap %d", n, maxAccess)
	}
	if need, _ := s.NeedsSSO(r, "acme/app"); !need {
		t.Fatal("another organization's refusals pushed out acme's")
	}
	// A "can see" answer read later (a repository list) wins.
	advance(time.Second)
	s.sessions[testSID].accessCache().Put("acme/app", seen{ok: true, at: s.cfg.Now()})
	if need, _ := s.NeedsSSO(r, "acme/app"); need {
		t.Fatal("a newer \"can see\" answer didn't win over the refusal")
	}
	// After the person authorizes on GitHub, CanSee drops the refusal.
	advance(accessTTL)
	g.set(func() { delete(g.sso, "acme"); g.visible["acme/app"] = true })
	mustCanSee(t, s, r, "acme/app", true)
	if _, ok := s.sessions[testSID].ssoAnswer("acme/app"); ok {
		t.Fatal("a \"can see\" answer kept the single sign-on refusal")
	}
}
