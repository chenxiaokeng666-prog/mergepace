package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// accountsWorld is a fake GitHub and a shared fake database, with copies
// of the server on a shared clock (#978).
type accountsWorld struct {
	t     *testing.T
	gh    *httptest.Server
	db    *memBackend
	mu    sync.Mutex
	now   time.Time
	login string // the login GitHub answers for user 7
	ttl   int    // expires_in GitHub answers (0: none)
}

func newAccountsWorld(t *testing.T) *accountsWorld {
	t.Helper()
	w := &accountsWorld{t: t, db: &memBackend{rows: map[string]SavedSession{}}, now: time.Now(), login: "octo", ttl: 28800}
	w.gh = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.mu.Lock()
		login, ttl := w.login, w.ttl
		w.mu.Unlock()
		switch r.URL.Path {
		case "/login/oauth/access_token":
			if ttl == 0 {
				rw.Write([]byte(`{"access_token":"gho_secret"}`))
				return
			}
			rw.Write([]byte(`{"access_token":"gho_secret","expires_in":` + strconv.Itoa(ttl) + `}`))
		case "/user":
			rw.Write([]byte(`{"login":"` + login + `","id":7}`))
		}
	}))
	t.Cleanup(w.gh.Close)
	return w
}

func (w *accountsWorld) clock() time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.now
}

func (w *accountsWorld) advance(d time.Duration) {
	w.mu.Lock()
	w.now = w.now.Add(d)
	w.mu.Unlock()
}

// copyOf is a server copy using the shared database (none when withDB is
// false).
func (w *accountsWorld) copyOf(withDB bool) *Sessions {
	w.t.Helper()
	s, err := New(Config{ClientID: "c", ClientSecret: "s", PublicURL: "http://localhost:8080", GitHubURL: w.gh.URL, APIURL: w.gh.URL,
		HTTP: w.gh.Client(), Now: w.clock})
	if err != nil {
		w.t.Fatal(err)
	}
	if withDB {
		s.UseDatabase(func() Backend { return w.db }, plainSealer{})
	}
	return s
}

// signIn signs in on s and returns the session cookie's value.
func (w *accountsWorld) signIn(s *Sessions) string {
	w.t.Helper()
	state := randomID()
	r := httptest.NewRequest(http.MethodGet, "/auth/callback?code=x&state="+state, nil)
	r.AddCookie(&http.Cookie{Name: "mp_state", Value: state + ".L2FjY291bnQ"}) // next: /account
	rec := httptest.NewRecorder()
	s.Callback(rec, r)
	for _, c := range rec.Result().Cookies() {
		if c.Name == "mp_session" && c.Value != "" {
			return c.Value
		}
	}
	w.t.Fatalf("no session: %d %s", rec.Code, rec.Body)
	return ""
}

func withCookie(method, path, sid string) *http.Request {
	r := httptest.NewRequest(method, path, nil)
	r.AddCookie(&http.Cookie{Name: "mp_session", Value: sid})
	return r
}

func everywhere(s *Sessions, sid string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/logout", strings.NewReader("everywhere=1"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.AddCookie(&http.Cookie{Name: "mp_session", Value: sid})
	w := httptest.NewRecorder()
	s.Logout(w, r)
	return w
}

// Signing in with GitHub makes an account the first time and finds it
// after (also after a login rename): the account ID is the same, kept by
// the GitHub user ID, never the login.
func TestSignInMakesAndFindsTheAccount(t *testing.T) {
	t.Parallel()
	w := newAccountsWorld(t)
	a := w.copyOf(true)
	first := a.Current(withCookie("GET", "/", w.signIn(a)))
	if first == nil || first.AccountID == 0 || first.ID != 7 {
		t.Fatalf("first sign-in: %+v, want an account", first)
	}
	w.mu.Lock()
	w.login = "octo-renamed"
	w.mu.Unlock()
	sid := w.signIn(a)
	again := a.Current(withCookie("GET", "/", sid))
	if again == nil || again.AccountID != first.AccountID || again.Login != "octo-renamed" {
		t.Fatalf("second sign-in: %+v, want account %d", again, first.AccountID)
	}
	// Another copy reads the account from the session row.
	if u := w.copyOf(true).Current(withCookie("GET", "/", sid)); u == nil || u.AccountID != first.AccountID {
		t.Fatalf("on another copy: %+v", u)
	}
	w.db.mu.Lock()
	ids := len(w.db.accounts)
	w.db.mu.Unlock()
	if ids != 1 {
		t.Fatalf("%d accounts, want 1", ids)
	}
}

// A session ends 2 hours after its last request, on every copy; one in use
// goes on until its end, which is never more than 12 hours after signing
// in. The idle end kept in the database is written at most about once per
// idleSlack while the session is in use.
func TestSessionsEndWhenIdle(t *testing.T) {
	t.Parallel()
	for _, withDB := range []bool{false, true} {
		t.Run(map[bool]string{false: "memory", true: "database"}[withDB], func(t *testing.T) {
			t.Parallel()
			w := newAccountsWorld(t)
			w.ttl = 0 // a token without an end: the session's own cap counts
			a := w.copyOf(withDB)
			sid := w.signIn(a)
			// In use every 30 minutes for 11.5 hours.
			for i := 0; i < 23; i++ {
				w.advance(30 * time.Minute)
				if a.Current(withCookie("GET", "/", sid)) == nil {
					t.Fatalf("a session in use ended after %v", time.Duration(i+1)*30*time.Minute)
				}
			}
			if withDB {
				// Another copy still takes it: the database's idle end moved on.
				if w.copyOf(true).Current(withCookie("GET", "/", sid)) == nil {
					t.Fatal("another copy refused a session in use")
				}
				w.db.mu.Lock()
				n := w.db.touches
				w.db.mu.Unlock()
				if n == 0 || n > 24 {
					t.Fatalf("%d idle writes for 23 uses 30 minutes apart", n)
				}
			}
			w.advance(31 * time.Minute) // 12 hours and a minute after signing in
			if a.Current(withCookie("GET", "/", sid)) != nil {
				t.Fatal("a session worked more than 12 hours after signing in")
			}

			sid = w.signIn(a)
			w.advance(idleTTL - time.Minute)
			if a.Current(withCookie("GET", "/", sid)) == nil {
				t.Fatal("a session ended before it was idle for 2 hours")
			}
			w.advance(idleTTL + time.Second)
			if a.Current(withCookie("GET", "/", sid)) != nil {
				t.Fatal("a session worked after 2 hours without a request")
			}
			if withDB && w.copyOf(true).Current(withCookie("GET", "/", sid)) != nil {
				t.Fatal("another copy took a session idle for 2 hours")
			}
			if !withDB {
				return
			}
			// In use only on copy b for 2.5 hours: copy a, which knew it but
			// got no request, still takes it (the database's idle end moved on).
			b := w.copyOf(true)
			sid = w.signIn(a)
			for i := 0; i < 5; i++ {
				w.advance(30 * time.Minute)
				if b.Current(withCookie("GET", "/", sid)) == nil {
					t.Fatalf("copy b refused a session in use after %v", time.Duration(i+1)*30*time.Minute)
				}
			}
			if a.Current(withCookie("GET", "/", sid)) == nil {
				t.Fatal("copy a signed out a session in use on copy b")
			}
			// Idle everywhere for 2 hours: both refuse it.
			w.advance(idleTTL + time.Second)
			if a.Current(withCookie("GET", "/", sid)) != nil || b.Current(withCookie("GET", "/", sid)) != nil {
				t.Fatal("a copy took a session idle for 2 hours everywhere")
			}
		})
	}
}

// "Sign out everywhere" ends every session of the account, on every copy
// (the other at its next check of the database), and after a restart. It
// needs a sign-in less than 10 minutes old (else back to the account page,
// which asks to sign in again), and a database.
func TestSignOutEverywhere(t *testing.T) {
	t.Parallel()
	w := newAccountsWorld(t)
	a, b := w.copyOf(true), w.copyOf(true)
	one, two := w.signIn(a), w.signIn(b)
	if !a.RecentSignIn(withCookie("GET", "/", one)) {
		t.Fatal("a fresh sign-in isn't recent")
	}
	list, err := a.SignIns(context.Background(), withCookie("GET", "/account", one))
	if err != nil || len(list) != 2 {
		t.Fatalf("sign-ins: %+v %v, want 2", list, err)
	}
	this := 0
	for _, s := range list {
		if s.This {
			this++
			if s.ID != hashID(one) {
				t.Fatalf("this browser's session: %+v", s)
			}
		}
	}
	if this != 1 {
		t.Fatalf("%d sessions marked this browser, want 1", this)
	}

	// Older than 10 minutes: not now.
	w.advance(FreshSignIn)
	if a.RecentSignIn(withCookie("GET", "/", one)) {
		t.Fatal("a 10-minute-old sign-in counts as recent")
	}
	if rec := everywhere(a, one); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != SignInAgainPath {
		t.Fatalf("with an old sign-in: %d %s, want back to the account page", rec.Code, rec.Header().Get("Location"))
	}
	if a.Current(withCookie("GET", "/", one)) == nil || b.Current(withCookie("GET", "/", two)) == nil {
		t.Fatal("an old sign-in signed out")
	}

	// A fresh sign-in on A: everything ends.
	three := w.signIn(a)
	rec := everywhere(a, three)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != SignedOutEverywherePath {
		t.Fatalf("sign out everywhere: %d %s", rec.Code, rec.Body)
	}
	if w.db.endedAt.IsZero() {
		t.Fatal("the database wasn't told")
	}
	for _, sid := range []string{one, two, three} {
		if a.Current(withCookie("GET", "/", sid)) != nil {
			t.Fatal("a session still works on the copy that signed out everywhere")
		}
	}
	// Before its next check, the other copy already refuses a form sent
	// with it (such as Allow on an agent app's consent page): a request
	// that changes something is checked with the database first.
	if b.Current(withCookie("POST", "/oauth/authorize", two)) != nil {
		t.Fatal("another copy took a form sent with a session signed out everywhere")
	}
	w.advance(recheckAfter)
	if b.Current(withCookie("GET", "/", two)) != nil {
		t.Fatal("a session still works on another copy after its next check")
	}
	if w.copyOf(true).Current(withCookie("GET", "/", one)) != nil {
		t.Fatal("a session came back after a restart")
	}
	if len(w.db.rows) != 0 {
		t.Fatalf("%d sessions left in the database", len(w.db.rows))
	}

	// Signed out: back to signing in.
	if rec := everywhere(a, three); rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/login") {
		t.Fatalf("signed out: %d %s", rec.Code, rec.Header().Get("Location"))
	}
}

// Without a database "Sign out everywhere" is refused (the connector's
// sign-ins can't be reached), and so it is while the database fails:
// nothing is ended, and the person is told to try again.
func TestSignOutEverywhereNeedsTheDatabase(t *testing.T) {
	t.Parallel()
	w := newAccountsWorld(t)
	mem := w.copyOf(false)
	if mem.CanSignOutEverywhere() {
		t.Fatal("without a database it says it can sign out everywhere")
	}
	sid := w.signIn(mem)
	if rec := everywhere(mem, sid); rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "needs Mergepace's database") {
		t.Fatalf("without a database: %d %s", rec.Code, rec.Body)
	}
	if mem.Current(withCookie("GET", "/", sid)) == nil {
		t.Fatal("refused, but signed out")
	}

	a := w.copyOf(true)
	sid = w.signIn(a)
	w.db.mu.Lock()
	w.db.fail = true
	w.db.mu.Unlock()
	rec := everywhere(a, sid)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "Try again") {
		t.Fatalf("the database failing: %d %s", rec.Code, rec.Body)
	}
	for _, c := range rec.Result().Cookies() {
		if c.Name == "mp_session" {
			t.Fatal("the cookie was cleared though nothing ended")
		}
	}
}

// A plain sign-out (no everywhere) still ends only this browser's session.
func TestPlainSignOutEndsOnlyThisSession(t *testing.T) {
	t.Parallel()
	w := newAccountsWorld(t)
	a := w.copyOf(true)
	one, two := w.signIn(a), w.signIn(a)
	r := httptest.NewRequest(http.MethodPost, "/logout", strings.NewReader(""))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.AddCookie(&http.Cookie{Name: "mp_session", Value: one})
	a.Logout(httptest.NewRecorder(), r)
	if a.Current(withCookie("GET", "/", one)) != nil || a.Current(withCookie("GET", "/", two)) == nil {
		t.Fatal("a plain sign-out ended the wrong sessions")
	}
}

func TestDeviceOf(t *testing.T) {
	t.Parallel()
	for ua, want := range map[string]string{
		"Mozilla/5.0 (X11; Linux x86_64; rv:128.0) Gecko/20100101 Firefox/128.0":                                                           "Firefox on Linux",
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.4 Safari/605.1.15":            "Safari on Mac",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0 Safari/537.36 Edg/124.0":            "Edge on Windows",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 17_4 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.4 Mobile Safari/604.1": "Safari on iPhone",
		"Mozilla/5.0 (Linux; Android 14) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0 Mobile Safari/537.36":                         "Chrome on Android",
		"curl/8.5.0": "",
		"":           "",
	} {
		if got := DeviceOf(ua); got != want {
			t.Errorf("DeviceOf(%q) = %q, want %q", ua, got, want)
		}
	}
}

// With a database, a sign-in that can't be saved there fails closed: a
// session kept in one copy's memory only would escape "Sign out
// everywhere" (#978).
func TestSignInFailsClosedWithoutSaving(t *testing.T) {
	t.Parallel()
	w := newAccountsWorld(t)
	callback := func(s *Sessions) *httptest.ResponseRecorder {
		state := randomID()
		r := httptest.NewRequest(http.MethodGet, "/auth/callback?code=x&state="+state, nil)
		r.AddCookie(&http.Cookie{Name: "mp_state", Value: state + ".L2FjY291bnQ"})
		rec := httptest.NewRecorder()
		s.Callback(rec, r)
		return rec
	}
	refused := func(why string, s *Sessions) {
		t.Helper()
		rec := callback(s)
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), MsgCantSignIn) {
			t.Fatalf("%s: %d %s", why, rec.Code, rec.Body)
		}
		for _, c := range rec.Result().Cookies() {
			if c.Name == "mp_session" && c.Value != "" {
				t.Fatalf("%s: a session cookie was set", why)
			}
		}
	}
	a := w.copyOf(true)
	w.db.mu.Lock()
	w.db.fail = true
	w.db.mu.Unlock()
	refused("the save fails", a)
	w.db.mu.Lock()
	w.db.fail = false
	w.db.mu.Unlock()

	notConnected, err := New(Config{ClientID: "c", ClientSecret: "s", PublicURL: "http://localhost:8080", GitHubURL: w.gh.URL, APIURL: w.gh.URL,
		HTTP: w.gh.Client(), Now: w.clock})
	if err != nil {
		t.Fatal(err)
	}
	notConnected.UseDatabase(func() Backend { return nil }, plainSealer{})
	refused("the database isn't connected yet", notConnected)

	// Once the database answers, signing in works again.
	if a.Current(withCookie("GET", "/", w.signIn(a))) == nil {
		t.Fatal("signing in after the database came back failed")
	}
}

// A copy that still trusts a session from memory doesn't take a form from
// it (such as Allow on an agent app's consent page) while the database
// can't answer: the session may have been ended by "Sign out everywhere"
// on another copy (#978).
func TestFormsRefusedWhileTheDatabaseCantConfirm(t *testing.T) {
	t.Parallel()
	w := newAccountsWorld(t)
	a, b := w.copyOf(true), w.copyOf(true)
	stolen := w.signIn(a)
	if b.Current(withCookie("POST", "/oauth/authorize", stolen)) == nil {
		t.Fatal("copy b didn't take the session")
	}
	if rec := everywhere(a, w.signIn(a)); rec.Code != http.StatusSeeOther {
		t.Fatalf("sign out everywhere: %d %s", rec.Code, rec.Body)
	}
	w.db.mu.Lock()
	w.db.fail = true
	w.db.mu.Unlock()
	w.advance(time.Second)
	if b.Current(withCookie("POST", "/oauth/authorize", stolen)) != nil {
		t.Fatal("a form was taken from a session ended on another copy while the database was down")
	}
	w.db.mu.Lock()
	w.db.fail = false
	w.db.mu.Unlock()
	if b.Current(withCookie("POST", "/oauth/authorize", stolen)) != nil {
		t.Fatal("the ended session works again once the database answers")
	}
}
