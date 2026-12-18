package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// memBackend is a Backend in memory, shared by the copies of a test.
type memBackend struct {
	mu   sync.Mutex
	rows map[string]SavedSession
	fail bool
	// delFail makes DeleteSignIn fail.
	delFail bool
	// read, when set, is told each LoadSignIn has read its row, and the
	// answer waits for release.
	read, release chan struct{}
	// readFail makes a LoadSignIn that waited for release fail then.
	readFail bool
	// accounts: the account of each identity (Display left out).
	accounts map[Identity]int64
	// touches counts TouchSignIn calls; endedAt is when
	// EndAccountSignIns last ran: SaveSignIn refuses a session made at or
	// before it, as the database does (#2123).
	touches int
	endedAt time.Time
}

func (m *memBackend) SaveSignIn(_ context.Context, s SavedSession, _ int) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return 0, errors.New("down")
	}
	if !m.endedAt.IsZero() && !s.Created.After(m.endedAt) {
		return 0, ErrSignedOutSince
	}
	if m.accounts == nil {
		m.accounts = map[Identity]int64{}
	}
	key := s.Identity
	key.Display = ""
	acc, ok := m.accounts[key]
	if !ok {
		acc = int64(len(m.accounts) + 100)
		m.accounts[key] = acc
	}
	s.User.AccountID = acc
	if s.IdleUntil.IsZero() || s.IdleUntil.After(s.Expires) {
		s.IdleUntil = s.Expires
	}
	m.rows[s.ID] = s
	return acc, nil
}

func (m *memBackend) LoadSignIn(_ context.Context, id string, now time.Time) (SavedSession, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return SavedSession{}, false, errors.New("down")
	}
	s, ok := m.rows[id]
	if m.read != nil {
		read, release := m.read, m.release
		m.mu.Unlock()
		read <- struct{}{}
		<-release
		m.mu.Lock()
		if m.readFail {
			return SavedSession{}, false, errors.New("down")
		}
	}
	idle := s.IdleUntil
	if idle.IsZero() {
		idle = s.Expires
	}
	return s, ok && now.Before(s.Expires) && now.Before(idle), nil
}

func (m *memBackend) DeleteSignIn(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail || m.delFail {
		return errors.New("down")
	}
	delete(m.rows, id)
	return nil
}

func (m *memBackend) TouchSignIn(_ context.Context, id string, idle time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return errors.New("down")
	}
	m.touches++
	if s, ok := m.rows[id]; ok && s.IdleUntil.Before(idle) {
		s.IdleUntil = idle
		if idle.After(s.Expires) {
			s.IdleUntil = s.Expires
		}
		m.rows[id] = s
	}
	return nil
}

func (m *memBackend) EndAccountSignIns(_ context.Context, account, user int64, now time.Time) (EndedSignIns, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return EndedSignIns{}, errors.New("down")
	}
	var out EndedSignIns
	for id, s := range m.rows {
		if (account != 0 && s.User.AccountID == account) || s.User.ID == user {
			delete(m.rows, id)
			out.Web++
		}
	}
	m.endedAt = now
	return out, nil
}

func (m *memBackend) AccountSignIns(_ context.Context, account, user int64, now time.Time) ([]SignIn, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return nil, errors.New("down")
	}
	var out []SignIn
	for id, s := range m.rows {
		if ((account != 0 && s.User.AccountID == account) || s.User.ID == user) && now.Before(s.Expires) && now.Before(s.IdleUntil) {
			out = append(out, SignIn{ID: id, Created: s.Created, Ends: s.IdleUntil, Where: s.Device})
		}
	}
	return out, nil
}

// plainSealer marks what it seals, bound to its ID.
type plainSealer struct{}

func (plainSealer) Seal(id, plain string) []byte { return []byte(id + "|" + plain) }
func (plainSealer) Open(id string, b []byte) (string, error) {
	rest, ok := strings.CutPrefix(string(b), id+"|")
	if !ok {
		return "", errors.New("can't open")
	}
	return rest, nil
}

// A session made on one copy works on another and after a restart; the
// database keeps only the ID's hash and the token sealed; signing out on
// one copy ends it on the others once they read it again.
func TestSessionsAcrossCopies(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login/oauth/access_token":
			w.Write([]byte(`{"access_token":"gho_secret","expires_in":28800}`))
		case "/user":
			w.Write([]byte(`{"login":"octo","id":7}`))
		}
	}))
	defer gh.Close()
	db := &memBackend{rows: map[string]SavedSession{}}
	now := time.Now()
	copyOf := func() *Sessions {
		s, err := New(Config{ClientID: "c", ClientSecret: "s", PublicURL: "http://localhost:8080", GitHubURL: gh.URL, APIURL: gh.URL,
			HTTP: gh.Client(), Now: func() time.Time { return now }})
		if err != nil {
			t.Fatal(err)
		}
		s.UseDatabase(func() Backend { return db }, plainSealer{})
		return s
	}
	a, b := copyOf(), copyOf()

	// Sign in on A.
	state := strings.Repeat("a", 64)
	r := httptest.NewRequest(http.MethodGet, "/auth/callback?code=x&state="+state, nil)
	r.AddCookie(&http.Cookie{Name: "mp_state", Value: state + ".Lw"})
	w := httptest.NewRecorder()
	a.Callback(w, r)
	var sid string
	for _, c := range w.Result().Cookies() {
		if c.Name == "mp_session" {
			sid = c.Value
		}
	}
	if sid == "" {
		t.Fatalf("no session: %d %s", w.Code, w.Body)
	}
	if _, ok := db.rows[sid]; ok || len(db.rows) != 1 {
		t.Fatal("the database keeps the session ID itself")
	}
	for _, row := range db.rows {
		if row.ID != hashID(sid) || string(row.Token) != sealID(row.ID)+"|gho_secret" {
			t.Fatalf("row %+v", row)
		}
	}
	withSession := func() *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.AddCookie(&http.Cookie{Name: "mp_session", Value: sid})
		return r
	}
	// Used on B, and on a restarted copy.
	if u := b.Current(withSession()); u == nil || u.Login != "octo" || u.ID != 7 {
		t.Fatalf("on B: %+v", u)
	}
	if b.session(withSession()).token != "gho_secret" {
		t.Fatal("token not opened on B")
	}
	if u := copyOf().Current(withSession()); u == nil {
		t.Fatal("a restart signed the person out")
	}
	// While the database doesn't answer, a session known here goes on.
	db.fail = true
	now = now.Add(time.Minute)
	if a.Current(withSession()) == nil {
		t.Fatal("a database error signed the person out")
	}
	db.fail = false
	// Signed out on B: ended on A at its next read.
	b.Logout(httptest.NewRecorder(), withSession())
	if a.Current(withSession()) != nil {
		t.Fatal("signed out on B, still signed in on A")
	}
}

// Without the database connected, sessions stay in memory.
func TestSessionsWithoutDatabaseNow(t *testing.T) {
	s, _ := New(Config{ClientID: "c", ClientSecret: "s", PublicURL: "http://localhost:8080"})
	s.UseDatabase(func() Backend { return nil }, plainSealer{})
	s.sessions[testSID] = &session{user: User{ID: 1}, expires: time.Now().Add(time.Hour)}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: "mp_session", Value: testSID})
	if s.Current(r) == nil {
		t.Fatal("a memory session was refused")
	}
}

// Signing out never reports success while the session goes on working in
// the database: when the delete fails, or the database isn't connected, the
// answer is 503 and the cookie stays, and signing in again over it is
// refused the same way.
func TestLogoutFailsClosed(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login/oauth/access_token":
			w.Write([]byte(`{"access_token":"gho_secret","expires_in":28800}`))
		case "/user":
			w.Write([]byte(`{"login":"octo","id":7}`))
		}
	}))
	defer gh.Close()
	db := &memBackend{rows: map[string]SavedSession{}}
	connected := true
	now := time.Now()
	copyOf := func() *Sessions {
		s, err := New(Config{ClientID: "c", ClientSecret: "s", PublicURL: "http://localhost:8080", GitHubURL: gh.URL, APIURL: gh.URL,
			HTTP: gh.Client(), Now: func() time.Time { return now }})
		if err != nil {
			t.Fatal(err)
		}
		s.UseDatabase(func() Backend {
			if !connected {
				return nil
			}
			return db
		}, plainSealer{})
		return s
	}
	a, b := copyOf(), copyOf()
	signIn := func(old string) (*httptest.ResponseRecorder, string) {
		state := strings.Repeat("a", 64)
		r := httptest.NewRequest(http.MethodGet, "/auth/callback?code=x&state="+state, nil)
		r.AddCookie(&http.Cookie{Name: "mp_state", Value: state + ".Lw"})
		if old != "" {
			r.AddCookie(&http.Cookie{Name: "mp_session", Value: old})
		}
		w := httptest.NewRecorder()
		a.Callback(w, r)
		for _, c := range w.Result().Cookies() {
			if c.Name == "mp_session" {
				return w, c.Value
			}
		}
		return w, ""
	}
	_, sid := signIn("")
	if sid == "" {
		t.Fatal("no session")
	}
	withSession := func() *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/logout", nil)
		r.AddCookie(&http.Cookie{Name: "mp_session", Value: sid})
		return r
	}
	refused := func(why string) {
		t.Helper()
		w := httptest.NewRecorder()
		a.Logout(w, withSession())
		if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "Try again") {
			t.Fatalf("%s: sign-out answered %d %q", why, w.Code, w.Body)
		}
		if len(w.Result().Cookies()) != 0 {
			t.Fatalf("%s: the cookie was cleared", why)
		}
		// A page read still works; a form isn't taken while the
		// database can't confirm the session (fail closed, #978).
		get := withSession()
		get.Method = http.MethodGet
		if a.Current(get) == nil {
			t.Fatalf("%s: dropped here though still valid in the database", why)
		}
	}
	db.delFail = true
	refused("delete fails")
	if w, got := signIn(sid); w.Code != http.StatusServiceUnavailable || got != "" {
		t.Fatalf("signing in again over a session that can't be ended: %d %q", w.Code, got)
	}
	db.delFail = false
	connected = false
	refused("database not connected")
	connected = true

	w := httptest.NewRecorder()
	a.Logout(w, withSession())
	if w.Code != http.StatusSeeOther {
		t.Fatalf("sign-out: %d", w.Code)
	}
	if a.Current(withSession()) != nil || b.Current(withSession()) != nil || copyOf().Current(withSession()) != nil {
		t.Fatal("the old cookie still works after signing out")
	}
}

// signedInCopy is a copy on db with a session for octo made on it, and a
// request carrying that session's cookie. now is its clock.
func signedInCopy(t *testing.T, db *memBackend, now *time.Time) (*Sessions, func() *http.Request) {
	t.Helper()
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login/oauth/access_token":
			w.Write([]byte(`{"access_token":"gho_secret","expires_in":28800}`))
		case "/user":
			w.Write([]byte(`{"login":"octo","id":7}`))
		}
	}))
	t.Cleanup(gh.Close)
	s, err := New(Config{ClientID: "c", ClientSecret: "s", PublicURL: "http://localhost:8080", GitHubURL: gh.URL, APIURL: gh.URL,
		HTTP: gh.Client(), Now: func() time.Time { return *now }})
	if err != nil {
		t.Fatal(err)
	}
	s.UseDatabase(func() Backend { return db }, plainSealer{})
	state := strings.Repeat("a", 64)
	r := httptest.NewRequest(http.MethodGet, "/auth/callback?code=x&state="+state, nil)
	r.AddCookie(&http.Cookie{Name: "mp_state", Value: state + ".Lw"})
	w := httptest.NewRecorder()
	s.Callback(w, r)
	var sid string
	for _, c := range w.Result().Cookies() {
		if c.Name == "mp_session" {
			sid = c.Value
		}
	}
	if sid == "" {
		t.Fatalf("no session: %d %s", w.Code, w.Body)
	}
	return s, func() *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.AddCookie(&http.Cookie{Name: "mp_session", Value: sid})
		return r
	}
}

// While the database doesn't answer, a saved session goes on working only
// for OutageMax after it was last confirmed there (fail closed: it may have
// been signed out on another copy); once the database answers, it works
// again (#1258).
func TestSessionRefusedAfterLongOutage(t *testing.T) {
	db := &memBackend{rows: map[string]SavedSession{}}
	now := time.Now()
	s, withSession := signedInCopy(t, db, &now)
	db.fail = true
	now = now.Add(OutageMax - time.Second)
	if s.Current(withSession()) == nil {
		t.Fatal("a short outage signed the person out")
	}
	now = now.Add(2 * time.Second)
	if s.Current(withSession()) != nil {
		t.Fatal("a session unconfirmed for longer than OutageMax still works")
	}
	db.fail = false
	if s.Current(withSession()) == nil {
		t.Fatal("once the database answers, the session doesn't work again")
	}
	// Not connected at all is no answer either.
	s.db = func() Backend { return nil }
	now = now.Add(OutageMax)
	if s.Current(withSession()) != nil {
		t.Fatal("with the database not connected, an old session still works")
	}
}

// A read of the database that started before a sign-out on the same copy
// doesn't put the session back in memory (#1258).
func TestSignOutDuringReadStaysOut(t *testing.T) {
	db := &memBackend{rows: map[string]SavedSession{}}
	now := time.Now()
	s, withSession := signedInCopy(t, db, &now)
	now = now.Add(recheckAfter + time.Second) // the next visit reads the database
	db.mu.Lock()
	db.read, db.release = make(chan struct{}), make(chan struct{})
	db.mu.Unlock()
	got := make(chan *User)
	go func() { got <- s.Current(withSession()) }()
	<-db.read // the row is read: the session was still there
	db.mu.Lock()
	db.read = nil
	db.mu.Unlock()
	w := httptest.NewRecorder()
	s.Logout(w, withSession())
	if w.Code != http.StatusSeeOther {
		t.Fatalf("sign-out: %d", w.Code)
	}
	close(db.release)
	if u := <-got; u != nil {
		t.Fatal("a read from before the sign-out answered signed in")
	}
	if s.Current(withSession()) != nil {
		t.Fatal("a read from before the sign-out put the session back")
	}
}

// A sign-out on this copy while the database read fails keeps the person
// signed out: the outage path checks the sign-outs too (#1320).
func TestSignOutDuringFailedReadStaysOut(t *testing.T) {
	db := &memBackend{rows: map[string]SavedSession{}}
	now := time.Now()
	s, withSession := signedInCopy(t, db, &now)
	now = now.Add(recheckAfter + time.Second) // the next visit reads the database
	db.mu.Lock()
	db.read, db.release, db.readFail = make(chan struct{}), make(chan struct{}), true
	db.mu.Unlock()
	got := make(chan *User)
	go func() { got <- s.Current(withSession()) }()
	<-db.read // the session was known here when the read began
	db.mu.Lock()
	db.read = nil
	db.mu.Unlock()
	w := httptest.NewRecorder()
	s.Logout(w, withSession())
	if w.Code != http.StatusSeeOther {
		t.Fatalf("sign-out: %d", w.Code)
	}
	close(db.release) // the read fails: no answer from the database
	if u := <-got; u != nil {
		t.Fatal("a failed read from before the sign-out answered signed in")
	}
}
