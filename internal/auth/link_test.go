package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// linkWorld is a copy on db whose GitHub signs in octo (7) for code "x"
// and octo-two (9) for code "two", with a session for octo made on it.
type linkWorld struct {
	s     *Sessions
	db    *memBackend
	sid   string
	now   *time.Time
	ghURL string
}

func newLinkWorld(t *testing.T, db Backend, mem *memBackend) *linkWorld {
	t.Helper()
	var who atomic.Value
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login/oauth/access_token":
			r.ParseForm()
			who.Store(r.Form.Get("code"))
			w.Write([]byte(`{"access_token":"gho_secret","expires_in":28800}`))
		case "/user":
			if who.Load() == "two" {
				w.Write([]byte(`{"login":"octo-two","id":9}`))
				return
			}
			w.Write([]byte(`{"login":"octo","id":7}`))
		}
	}))
	t.Cleanup(gh.Close)
	now := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	lw := &linkWorld{db: mem, now: &now, ghURL: gh.URL}
	s, err := New(Config{ClientID: "c", ClientSecret: "s", PublicURL: "http://localhost:8080", GitHubURL: gh.URL, APIURL: gh.URL,
		HTTP: gh.Client(), Now: func() time.Time { return *lw.now }})
	if err != nil {
		t.Fatal(err)
	}
	s.UseDatabase(func() Backend { return db }, plainSealer{})
	lw.s = s
	state := strings.Repeat("a", 64)
	r := httptest.NewRequest(http.MethodGet, "/auth/callback?code=x&state="+state, nil)
	r.AddCookie(&http.Cookie{Name: "mp_state", Value: state + ".Lw"})
	w := httptest.NewRecorder()
	s.Callback(w, r)
	lw.sid = cookieOf(w, "mp_session")
	if lw.sid == "" {
		t.Fatalf("no session: %d %s", w.Code, w.Body)
	}
	return lw
}

func cookieOf(w *httptest.ResponseRecorder, name string) string {
	for _, c := range w.Result().Cookies() {
		if c.Name == name && c.MaxAge >= 0 {
			return c.Value
		}
	}
	return ""
}

// req is a request to path from the browser holding session sid ("" for
// none) and the cookies of the answers given.
func req(method, path, sid string, from ...*httptest.ResponseRecorder) *http.Request {
	r := httptest.NewRequest(method, path, nil)
	if sid != "" {
		r.AddCookie(&http.Cookie{Name: "mp_session", Value: sid})
	}
	for _, w := range from {
		for _, c := range w.Result().Cookies() {
			if c.Name != "mp_session" && c.MaxAge >= 0 {
				r.AddCookie(c)
			}
		}
	}
	return r
}

// Linking GitHub proves the second identity and signs nobody in: only a
// return carrying the state this browser's session started, to the same
// session, is the link's; the proof it leaves works only for that session
// and for 10 minutes.
func TestLinkGitHub(t *testing.T) {
	t.Parallel()
	mem := &memBackend{rows: map[string]SavedSession{}}
	lw := newLinkWorld(t, mem, mem)
	s := lw.s

	// Without a session, nothing starts.
	w := httptest.NewRecorder()
	if to, err := s.StartLink(w, req(http.MethodPost, "/account/link/github", "")); err == nil || to != "" || cookieOf(w, "mp_link") != "" {
		t.Fatalf("a link started without a session: %q %v", to, err)
	}

	start := httptest.NewRecorder()
	to, err := s.StartLink(start, req(http.MethodPost, "/account/link/github", lw.sid))
	if err != nil {
		t.Fatal(err)
	}
	loc, _ := url.Parse(to)
	state := loc.Query().Get("state")
	if !strings.HasPrefix(loc.String(), lw.ghURL+"/login/oauth/authorize") || !ValidID(state) ||
		loc.Query().Get("prompt") != "select_account" || cookieOf(start, "mp_link") == "" {
		t.Fatalf("start: %s", loc)
	}

	// Returned to another session of this browser: not the link's. It is
	// an ordinary sign-in, which has no state of its own here, and fails.
	other := newLinkWorld(t, mem, mem) // another session on the same database
	w = httptest.NewRecorder()
	s.Callback(w, req(http.MethodGet, "/auth/callback?code=two&state="+state, other.sid, start))
	if w.Code != http.StatusBadRequest || cookieOf(w, "mp_link_proof") != "" || cookieOf(w, "mp_session") != "" {
		t.Fatalf("a link returned to another session: %d %v", w.Code, w.Result().Cookies())
	}
	// With another state: not the link's either.
	w = httptest.NewRecorder()
	s.Callback(w, req(http.MethodGet, "/auth/callback?code=two&state="+strings.Repeat("b", 64), lw.sid, start))
	if w.Code != http.StatusBadRequest || cookieOf(w, "mp_link_proof") != "" {
		t.Fatalf("a return with another state: %d", w.Code)
	}

	rows := len(mem.rows)
	back := httptest.NewRecorder()
	s.Callback(back, req(http.MethodGet, "/auth/callback?code=two&state="+state, lw.sid, start))
	if back.Code != http.StatusSeeOther || back.Header().Get("Location") != LinkPath {
		t.Fatalf("link return: %d %s %s", back.Code, back.Header().Get("Location"), back.Body)
	}
	if cookieOf(back, "mp_session") != "" || len(mem.rows) != rows {
		t.Fatal("the link's return signed someone in")
	}
	id, ok := s.LinkProofOf(req(http.MethodGet, LinkPath, lw.sid, back))
	if want := (Identity{Provider: ProviderGitHub, Issuer: lw.ghURL, Subject: "9", Display: "octo-two"}); !ok || id != want {
		t.Fatalf("proof: %+v %v; want %+v", id, ok, want)
	}
	if _, ok := s.LinkProofOf(req(http.MethodGet, LinkPath, other.sid, back)); ok {
		t.Fatal("the proof worked for another session")
	}
	*lw.now = lw.now.Add(FreshSignIn)
	if _, ok := s.LinkProofOf(req(http.MethodGet, LinkPath, lw.sid, back)); ok {
		t.Fatal("the proof worked after 10 minutes")
	}
}

// A cancelled link says so and proves nothing.
func TestLinkCancelled(t *testing.T) {
	t.Parallel()
	mem := &memBackend{rows: map[string]SavedSession{}}
	lw := newLinkWorld(t, mem, mem)
	start := httptest.NewRecorder()
	to, err := lw.s.StartLink(start, req(http.MethodPost, "/account/link/github", lw.sid))
	if err != nil {
		t.Fatal(err)
	}
	loc, _ := url.Parse(to)
	w := httptest.NewRecorder()
	lw.s.Callback(w, req(http.MethodGet, "/auth/callback?error=access_denied&state="+loc.Query().Get("state"), lw.sid, start))
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "Nothing was linked") || cookieOf(w, "mp_link_proof") != "" {
		t.Fatalf("cancelled: %d %s", w.Code, w.Body)
	}
}

// Freshness: a GitHub sign-in counts for 10 minutes; a company one counts
// as a company's.
func TestFreshness(t *testing.T) {
	t.Parallel()
	mem := &memBackend{rows: map[string]SavedSession{}}
	lw := newLinkWorld(t, mem, mem)
	if f := lw.s.Freshness(req(http.MethodGet, "/", lw.sid)); f != FreshCodeHost {
		t.Fatalf("fresh GitHub sign-in: %v", f)
	}
	at, id, ok := lw.s.SignedIn(req(http.MethodGet, "/", lw.sid))
	if !ok || !at.Equal(*lw.now) || id.Subject != "7" || id.Provider != ProviderGitHub {
		t.Fatalf("signed in: %v %+v %v", at, id, ok)
	}
	if f := lw.s.Freshness(req(http.MethodGet, "/", "")); f != NotFresh {
		t.Fatalf("no session: %v", f)
	}
	*lw.now = lw.now.Add(FreshSignIn)
	if f := lw.s.Freshness(req(http.MethodGet, "/", lw.sid)); f != NotFresh {
		t.Fatalf("10 minutes later: %v", f)
	}

	w := httptest.NewRecorder()
	if err := lw.s.SignInAccount(w, req(http.MethodGet, "/auth/company/callback", ""), acmeSignIn(*lw.now)); err != nil {
		t.Fatal(err)
	}
	if f := lw.s.Freshness(req(http.MethodGet, "/", cookieOf(w, "mp_session"))); f != FreshCompany {
		t.Fatalf("company sign-in: %v", f)
	}
	if _, _, ok := lw.s.SignedIn(req(http.MethodGet, "/", cookieOf(w, "mp_session"))); ok {
		t.Fatal("a company session acts with a GitHub identity")
	}
}

// noticeBackend is memBackend with account changes waiting.
type noticeBackend struct {
	*memBackend
	has    bool
	before time.Time
}

func (n *noticeBackend) HasAccountChanges(_ context.Context, account int64, before time.Time) (bool, error) {
	n.before = before
	return n.has && account != 0, nil
}

// A sign-in after the account's sign-in methods changed goes to the
// account page first, keeping where it was going; without changes it
// goes straight there.
func TestSignInLandsOnNotice(t *testing.T) {
	t.Parallel()
	mem := &memBackend{rows: map[string]SavedSession{}}
	nb := &noticeBackend{memBackend: mem, has: true}
	lw := newLinkWorld(t, nb, mem)
	state := strings.Repeat("c", 64)
	signIn := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/auth/callback?code=x&state="+state, nil)
		r.AddCookie(&http.Cookie{Name: "mp_state", Value: lw.s.stateValue(state, "/connect", *lw.now)})
		w := httptest.NewRecorder()
		lw.s.Callback(w, r)
		return w
	}
	if w := signIn(); w.Code != http.StatusSeeOther || w.Header().Get("Location") != NoticePath+"?next=%2Fconnect" || !nb.before.Equal(*lw.now) {
		t.Fatalf("sign-in with changes: %d %s (asked before %v)", w.Code, w.Header().Get("Location"), nb.before)
	}
	nb.has = false
	if w := signIn(); w.Header().Get("Location") != "/connect" {
		t.Fatalf("sign-in without changes: %s", w.Header().Get("Location"))
	}
	nb.has = true
	w := httptest.NewRecorder()
	to, err := lw.s.SignInAccountTo(w, req(http.MethodGet, "/auth/company/callback", ""), acmeSignIn(*lw.now), "/")
	if err != nil || to != NoticePath {
		t.Fatalf("company sign-in with changes: %q %v", to, err)
	}
}
