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

	"github.com/mergepace/mergepace/internal/oauth"
)

// countingBackend counts the sessions read from the database.
type countingBackend struct {
	*memBackend
	reads atomic.Int64
}

func (c *countingBackend) LoadSignIn(ctx context.Context, id string, now time.Time) (SavedSession, bool, error) {
	c.reads.Add(1)
	return c.memBackend.LoadSignIn(ctx, id, now)
}

// #2140: Check gives the person and why there is none from one read of
// the database, so the reason given is the reason the form was refused.
func TestCheckReadsOnce(t *testing.T) {
	t.Parallel()
	w := newAccountsWorld(t)
	a := w.copyOf(true)
	sid := w.signIn(a)
	db := &countingBackend{memBackend: w.db}
	a.UseDatabase(func() Backend { return db }, plainSealer{})
	form := withCookie("POST", "/oauth/authorize", sid)

	if u, why := a.Check(form); u == nil || u.Login != "octo" || why != NotRefused {
		t.Fatalf("saved session: %v %v, want octo", u, why)
	}
	w.db.mu.Lock()
	w.db.fail = true
	w.db.mu.Unlock()
	db.reads.Store(0)
	if u, why := a.Check(form); u != nil || why != RefusedOutage {
		t.Fatalf("database down: %v %v, want RefusedOutage", u, why)
	}
	if n := db.reads.Load(); n != 1 {
		t.Fatalf("database read %d times, want once", n)
	}
	if u, why := a.Check(httptest.NewRequest("POST", "/oauth/authorize", nil)); u != nil || why != RefusedEnded {
		t.Fatalf("no cookie: %v %v, want RefusedEnded", u, why)
	}
}

// #2140: a session not saved to the database, during an outage, is told
// to try again in a minute: signing in again would fail too
// (MsgCantSignIn). Once the database answers, to sign in again.
func TestUnsavedSessionDuringOutage(t *testing.T) {
	t.Parallel()
	w := newAccountsWorld(t)
	a, sid := w.unsavedSession()
	form := withCookie("POST", "/oauth/authorize", sid)
	w.db.mu.Lock()
	w.db.fail = true
	w.db.mu.Unlock()
	if u, why := a.Check(form); u != nil || why != RefusedOutage {
		t.Fatalf("unsaved, database down: %v %v, want RefusedOutage", u, why)
	}
	w.db.mu.Lock()
	w.db.fail = false
	w.db.mu.Unlock()
	if u, why := a.Check(form); u != nil || why != RefusedUnsaved {
		t.Fatalf("unsaved, database up: %v %v, want RefusedUnsaved", u, why)
	}
	// No database to read at all: still refused, as an outage.
	a.UseDatabase(func() Backend { return nil }, plainSealer{})
	if u, why := a.Check(form); u != nil || why != RefusedOutage {
		t.Fatalf("unsaved, no database: %v %v, want RefusedOutage", u, why)
	}
}

// #2140: the connector's authorization server gets the person, each
// reason as its own, a reason it doesn't know as ended (fail closed), and
// both sign-in links coming back to next.
func TestForConnector(t *testing.T) {
	t.Parallel()
	for why, want := range map[Refusal]oauth.Refusal{
		NotRefused:     oauth.RefusalEnded, // never asked: no one is a refusal
		RefusedEnded:   oauth.RefusalEnded,
		RefusedUnsaved: oauth.RefusalSignInAgain,
		RefusedOutage:  oauth.RefusalOutage,
		Refusal(99):    oauth.RefusalEnded,
	} {
		if got := connectorRefusal(why); got != want {
			t.Errorf("connectorRefusal(%d) = %d, want %d", why, got, want)
		}
	}

	w := newAccountsWorld(t)
	a, unsaved := w.unsavedSession()
	o := oauth.New("https://m.example", []byte("0123456789abcdef0123456789abcdef"))
	a.ForConnector(o)
	saved := w.signIn(a)
	if u, _ := o.Check(withCookie("GET", "/oauth/authorize", saved)); u == nil || u.Login != "octo" || u.ID != 7 {
		t.Fatalf("Check, consent page: %+v, want octo (7)", u)
	}
	if u, _ := o.Check(withCookie("POST", "/oauth/authorize", saved)); u == nil || u.ID != 7 {
		t.Fatalf("Check, saved: %+v, want octo (7)", u)
	}
	if u, why := o.Check(withCookie("POST", "/oauth/authorize", unsaved)); u != nil || why != oauth.RefusalSignInAgain {
		t.Fatalf("Check, unsaved: %+v %v, want RefusalSignInAgain", u, why)
	}
	next := "/oauth/authorize?client_id=c&state=a b"
	for name, link := range map[string]string{"LoginURL": o.LoginURL(next), "SignInURL": o.SignInURL(next)} {
		u, err := url.Parse(link)
		if err != nil || u.Query().Get("next") != next {
			t.Errorf("%s: %q doesn't come back to %q", name, link, next)
		}
	}
	if p, _ := url.Parse(o.SignInURL(next)); p.Path != "/login/github" {
		t.Errorf("SignInURL starts at %s, want GitHub sign-in straight away", p.Path)
	}
}

// #2102: the connector gets the person's account by its ID and this
// browser session's hash, so the sign-in joins the account without a
// lookup by GitHub identity and is refused once the session ends.
func TestConnectorCheckGivesAccountAndSession(t *testing.T) {
	t.Parallel()
	w := newAccountsWorld(t)
	a := w.copyOf(true)
	sid := w.signIn(a)
	o := oauth.New("http://localhost:8080", []byte("0123456789abcdef0123456789abcdef"))
	a.ForConnector(o)
	u, _ := o.Check(withCookie("POST", "/oauth/authorize", sid))
	if u == nil || u.ID != 7 || u.AccountID == 0 || u.Session != hashID(sid) {
		t.Fatalf("connector user %+v, want octo's account and session %s", u, hashID(sid))
	}
	if acc := a.Current(withCookie("GET", "/", sid)).AccountID; u.AccountID != acc {
		t.Fatalf("account %d, want %d", u.AccountID, acc)
	}
}

// #2102: without a database, the authorization server asks whether the
// browser session that allowed an app is still signed in here: not once it
// signed out or ended, nor for a session not known here.
func TestSessionLiveWithoutDatabase(t *testing.T) {
	t.Parallel()
	w := newAccountsWorld(t)
	a := w.copyOf(false)
	o := oauth.New("http://localhost:8080", []byte("0123456789abcdef0123456789abcdef"))
	a.ForConnector(o)
	if o.SessionLive == nil {
		t.Fatal("ForConnector left SessionLive unset")
	}
	one, two := w.signIn(a), w.signIn(a)
	if !o.SessionLive(hashID(one)) || !o.SessionLive(hashID(two)) {
		t.Fatal("signed-in sessions not live")
	}
	r := httptest.NewRequest("POST", "/logout", strings.NewReader(""))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.AddCookie(&http.Cookie{Name: "mp_session", Value: one})
	a.Logout(httptest.NewRecorder(), r)
	if o.SessionLive(hashID(one)) {
		t.Fatal("a signed-out session is still live")
	}
	if !o.SessionLive(hashID(two)) {
		t.Fatal("signing out one browser ended another")
	}
	if o.SessionLive(hashID(randomID())) || o.SessionLive("") {
		t.Fatal("an unknown session counts as live")
	}
	w.advance(400 * 24 * time.Hour)
	if o.SessionLive(hashID(two)) {
		t.Fatal("an ended session is still live")
	}
}
