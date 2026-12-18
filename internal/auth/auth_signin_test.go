package auth

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/access"
)

func TestSessionsPerAccountAreCapped(t *testing.T) {
	s, _ := New(Config{ClientID: "c", ClientSecret: "s", PublicURL: "https://x.example"})
	now := time.Now()
	s.mu.Lock()
	for i := 0; i < 50; i++ {
		s.makeRoom(User{ID: 1})
		s.sessions[randomID()] = &session{user: User{ID: 1}, created: now.Add(time.Duration(i) * time.Second), expires: now.Add(time.Hour)}
	}
	s.makeRoom(User{ID: 2})
	s.sessions[randomID()] = &session{user: User{ID: 2}, created: now, expires: now.Add(time.Hour)}
	n := len(s.sessions)
	s.mu.Unlock()
	if n != maxUserSession+1 {
		t.Fatalf("%d sessions, want %d for the busy account plus 1", n, maxUserSession+1)
	}
}

// The state cookie is checked for length and form before it is split or
// decoded; the longest one Login sets is still accepted.
func TestStateCookieForm(t *testing.T) {
	t.Parallel()
	id := randomID()
	longest := "/" + strings.Repeat("a", maxNext-2)
	if !SafeNext(longest) || SafeNext(longest+"a") {
		t.Fatal("maxNext doesn't match SafeNext")
	}
	s, _ := New(Config{ClientID: "c", ClientSecret: "s", PublicURL: "http://localhost:8080"})
	w := httptest.NewRecorder()
	s.Login(w, httptest.NewRequest(http.MethodGet, "/login/github?next="+url.QueryEscape(longest), nil))
	var set string
	for _, c := range w.Result().Cookies() {
		if c.Name == "mp_state" {
			set = c.Value
		}
	}
	if len(set) != maxStateLen {
		t.Fatalf("Login set a %d-byte state cookie, want %d", len(set), maxStateLen)
	}
	now := time.Now()
	if _, next, _, ok := s.parseState(set, now); !ok || next != longest {
		t.Fatalf("the longest state cookie Login sets is refused")
	}
	enc := base64.RawURLEncoding.EncodeToString([]byte("/x"))
	// A cookie made before sign-ins carried when they began: taken as
	// begun as early as its cookie allows (fail closed, #2102).
	if got, next, at, ok := s.parseState(id+"."+enc, now); !ok || got != id || next != "/x" || !at.Equal(now.Add(-stateTTL)) {
		t.Fatalf("parseState = %q, %q, %v, %v", got, next, at, ok)
	}
	began := time.UnixMicro(now.UnixMicro() - 1234)
	signed := s.stateValue(id, "/x", began)
	if got, next, at, ok := s.parseState(signed, now); !ok || got != id || next != "/x" || !at.Equal(began) {
		t.Fatalf("parseState(signed) = %q, %q, %v, %v", got, next, at, ok)
	}
	parts := strings.Split(signed, ".")
	other, _ := New(Config{ClientID: "c", ClientSecret: "another", PublicURL: "http://localhost:8080"})
	for _, v := range []string{"", id, id + ".", "." + enc, strings.Repeat("A", idLen) + "." + enc,
		id[:idLen-1] + "." + enc, id + "a." + enc, id + ".%%%", id + "." + strings.Repeat("A", maxStateLen-idLen),
		// A later start, or a signature that isn't this server's.
		parts[0] + "." + parts[1] + "." + strconv.FormatInt(now.UnixMicro()+1, 10) + "." + parts[3],
		other.stateValue(id, "/x", began),
		parts[0] + "." + parts[1] + "." + parts[2] + "." + strings.Repeat("0", stateSigLen),
		parts[0] + "." + parts[1] + "." + parts[2],
		signed + "." + parts[3]} {
		if _, _, _, ok := s.parseState(v, now); ok {
			t.Errorf("parseState(%.80q) accepted", v)
		}
	}

	// A state cookie that isn't of the form Login sets doesn't sign in,
	// even when the state matches.
	for _, v := range []string{"A" + id[1:] + "." + enc, id + "." + strings.Repeat("A", maxStateLen-idLen)} {
		state := strings.SplitN(v, ".", 2)[0]
		r := httptest.NewRequest(http.MethodGet, "/auth/callback?code=x&state="+state, nil)
		r.AddCookie(&http.Cookie{Name: "mp_state", Value: v})
		w := httptest.NewRecorder()
		s.Callback(w, r)
		if w.Code != http.StatusBadRequest {
			t.Errorf("%d-byte state cookie: sign-in answered %d, want 400", len(v), w.Code)
		}
	}
}

// A sign-in with a company makes a saved session with no GitHub sign-in:
// Account gives it, with its sign-ins and account for the access check,
// on this copy and another; Current and Check never do, so nothing that
// reads GitHub or a code host role sees it; it has no token and can't
// sign out everywhere; it ends when its sign-in is gone.
func TestSignInAccount(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	db := &memBackend{rows: map[string]SavedSession{}}
	s := companyCopy(t, db, &now)
	w := httptest.NewRecorder()
	if err := s.SignInAccount(w, httptest.NewRequest(http.MethodGet, "/auth/company/callback", nil), acmeSignIn(now)); err != nil {
		t.Fatal(err)
	}
	var sid string
	for _, c := range w.Result().Cookies() {
		if c.Name == "mp_session" {
			sid = c.Value
		}
	}
	if !ValidID(sid) {
		t.Fatalf("no session cookie: %v", w.Result().Cookies())
	}
	req := func(method string) *http.Request {
		r := httptest.NewRequest(method, "/", nil)
		r.AddCookie(&http.Cookie{Name: "mp_session", Value: sid})
		return r
	}
	check := func(name string, s *Sessions) {
		t.Helper()
		u := s.Account(req(http.MethodGet))
		if u == nil || u.ID != 0 || u.Login != "" || u.AccountID != 100 || u.Session == nil || u.Session.CodeHost ||
			len(u.Session.SignIns) != 1 || u.Session.SignIns[0].Provider != "p-acme" {
			t.Fatalf("%s: Account %+v", name, u)
		}
		who := u.Who()
		if who.Account != 100 || who.AccountID != 0 || who.Via != access.ViaWeb || who.Session == nil || who.Session.CodeHost {
			t.Fatalf("%s: Who %+v", name, who)
		}
		if s.Current(req(http.MethodGet)) != nil {
			t.Fatalf("%s: Current gave a session with no GitHub sign-in", name)
		}
		if u, why := s.Check(req(http.MethodPost)); u != nil || why == NotRefused {
			t.Fatalf("%s: Check gave a session with no GitHub sign-in: %+v %v", name, u, why)
		}
		if s.CanWrite(req(http.MethodGet), "acme/app") || s.CanSeePrivate(req(http.MethodGet), "acme/app") || s.RecentSignIn(req(http.MethodGet)) {
			t.Fatalf("%s: a session with no GitHub sign-in reads GitHub", name)
		}
		if _, _, ok := s.ReadToken(req(http.MethodGet), "acme/app"); ok {
			t.Fatalf("%s: a session with no GitHub sign-in has a token", name)
		}
		if repos, _ := s.Repos(context.Background(), req(http.MethodGet)); len(repos) != 0 {
			t.Fatalf("%s: a session with no GitHub sign-in listed repositories", name)
		}
	}
	check("this copy", s)
	row := db.rows[hashID(sid)]
	if row.User.ID != 0 || len(row.Token) != 0 || row.Identity.Provider != "p-acme" || len(row.SignIns) != 1 {
		t.Fatalf("saved %+v", row)
	}
	other := companyCopy(t, db, &now)
	check("another copy", other)

	w = httptest.NewRecorder()
	r := req(http.MethodPost)
	r.Body = io.NopCloser(strings.NewReader("everywhere=1"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	s.Logout(w, r)
	if w.Code != http.StatusForbidden || db.rows[hashID(sid)].ID == "" {
		t.Fatalf("sign out everywhere with only a company sign-in: %d, row kept %v", w.Code, db.rows[hashID(sid)].ID != "")
	}

	// The organization's sign-in changed: the session has no sign-in
	// left, and ends at the next read on every copy.
	db.mu.Lock()
	row = db.rows[hashID(sid)]
	row.SignIns = nil
	db.rows[hashID(sid)] = row
	db.mu.Unlock()
	now = now.Add(recheckAfter + time.Second)
	for name, c := range map[string]*Sessions{"this copy": s, "a new copy": companyCopy(t, db, &now)} {
		if u := c.Account(req(http.MethodGet)); u != nil {
			t.Errorf("%s: a session whose only sign-in is gone: %+v", name, u)
		}
	}
}

// SignInAccount fails closed: never for GitHub's provider or an identity
// without a subject, never without the database, never when it can't
// save, and never for a sign-in begun before the account signed out
// everywhere. Each refusal sets no session and says what to do next.
func TestSignInAccountRefused(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	gitHub := acmeSignIn(now)
	gitHub.Identity.Provider, gitHub.SignIn.Provider = ProviderGitHub, ProviderGitHub
	noSubject := acmeSignIn(now)
	noSubject.Identity.Subject = ""
	mismatch := acmeSignIn(now)
	mismatch.SignIn.Provider = "p-other"
	noDB, err := New(Config{ClientID: "c", ClientSecret: "s", PublicURL: "http://localhost:8080", Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	down := &memBackend{rows: map[string]SavedSession{}, fail: true}
	signedOut := &memBackend{rows: map[string]SavedSession{}, endedAt: now}
	for name, c := range map[string]struct {
		s    *Sessions
		a    AccountSignIn
		want string
	}{
		"GitHub's provider":          {companyCopy(t, &memBackend{rows: map[string]SavedSession{}}, &now), gitHub, MsgCantSignIn},
		"no subject":                 {companyCopy(t, &memBackend{rows: map[string]SavedSession{}}, &now), noSubject, MsgCantSignIn},
		"another provider's sign-in": {companyCopy(t, &memBackend{rows: map[string]SavedSession{}}, &now), mismatch, MsgCantSignIn},
		"no database":                {noDB, acmeSignIn(now), MsgCantSignIn},
		"database down":              {companyCopy(t, down, &now), acmeSignIn(now), MsgCantSignIn},
		"signed out since":           {companyCopy(t, signedOut, &now), acmeSignIn(now), MsgSignedOutSince},
	} {
		w := httptest.NewRecorder()
		err := c.s.SignInAccount(w, httptest.NewRequest(http.MethodGet, "/auth/company/callback", nil), c.a)
		if err == nil || err.Error() != c.want {
			t.Errorf("%s: %v; want %q", name, err, c.want)
		}
		for _, ck := range w.Result().Cookies() {
			if ck.Name == "mp_session" && ck.MaxAge >= 0 && ck.Value != "" {
				t.Errorf("%s: a session cookie was set", name)
			}
		}
	}
}

// A pending sign-in comes back once, to the browser and session that
// started it, within 10 minutes, as it was signed: never after, never to
// another session, never changed.
func TestPendingSignIn(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	s := companyCopy(t, &memBackend{rows: map[string]SavedSession{}}, &now)
	set := func(r *http.Request, payload string) *http.Cookie {
		t.Helper()
		w := httptest.NewRecorder()
		if err := s.SetPending(w, r, []byte(payload)); err != nil {
			t.Fatal(err)
		}
		for _, c := range w.Result().Cookies() {
			if c.Name == "mp_pending" && c.HttpOnly && c.SameSite == http.SameSiteLaxMode && c.MaxAge == 600 {
				return c
			}
		}
		t.Fatalf("no pending cookie: %v", w.Result().Cookies())
		return nil
	}
	take := func(c *http.Cookie, session string) (string, time.Time, bool) {
		r := httptest.NewRequest(http.MethodGet, "/auth/company/callback", nil)
		if c != nil {
			r.AddCookie(c)
		}
		if session != "" {
			r.AddCookie(&http.Cookie{Name: "mp_session", Value: session})
		}
		w := httptest.NewRecorder()
		p, at, ok := s.TakePending(w, r)
		cleared := false
		for _, ck := range w.Result().Cookies() {
			cleared = cleared || (ck.Name == "mp_pending" && ck.MaxAge < 0)
		}
		if !cleared {
			t.Error("TakePending left the cookie")
		}
		return string(p), at, ok
	}
	plain := httptest.NewRequest(http.MethodGet, "/login/company", nil)
	c := set(plain, `{"org":"acme"}`)
	if p, at, ok := take(c, ""); !ok || p != `{"org":"acme"}` || !at.Equal(now) {
		t.Fatalf("taken: %q %v %v", p, at, ok)
	}
	if _, _, ok := take(nil, ""); ok {
		t.Fatal("taken without a cookie")
	}
	if _, _, ok := take(c, testSID); ok {
		t.Fatal("taken by another session than the one that started it")
	}
	withSession := httptest.NewRequest(http.MethodGet, "/login/company", nil)
	withSession.AddCookie(&http.Cookie{Name: "mp_session", Value: testSID})
	bound := set(withSession, "x")
	if _, _, ok := take(bound, ""); ok {
		t.Fatal("a pending sign-in of a session taken without it")
	}
	if p, _, ok := take(bound, testSID); !ok || p != "x" {
		t.Fatal("a pending sign-in not given back to its session")
	}
	changed := *c
	changed.Value = base64.RawURLEncoding.EncodeToString([]byte(`{"org":"beta"}`)) + c.Value[strings.Index(c.Value, "."):]
	if _, _, ok := take(&changed, ""); ok {
		t.Fatal("a changed pending sign-in was taken")
	}
	old := set(plain, "y")
	now = now.Add(10 * time.Minute)
	if _, _, ok := take(old, ""); ok {
		t.Fatal("a pending sign-in 10 minutes old was taken")
	}
	if err := s.SetPending(httptest.NewRecorder(), plain, make([]byte, MaxPending+1)); err == nil {
		t.Fatal("kept a pending sign-in over MaxPending")
	}
	if err := s.SetPending(httptest.NewRecorder(), plain, nil); err == nil {
		t.Fatal("kept an empty pending sign-in")
	}
}
