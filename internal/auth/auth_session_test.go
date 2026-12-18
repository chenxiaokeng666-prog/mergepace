package auth

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// A session cookie that isn't a session ID Mergepace makes is ignored
// before any work: signing out, signing in over it and reading the
// session neither ask the database nor remember it, however long it is.
func TestMalformedSessionCookieIgnored(t *testing.T) {
	t.Parallel()
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login/oauth/access_token":
			w.Write([]byte(`{"access_token":"gho_secret","expires_in":28800}`))
		case "/user":
			w.Write([]byte(`{"login":"octo","id":7}`))
		}
	}))
	defer gh.Close()
	for _, v := range []string{"sid", strings.Repeat("A", 64), strings.Repeat("a", 65), strings.Repeat("x", 1<<20)} {
		db := &countBackend{memBackend: memBackend{rows: map[string]SavedSession{}}}
		s, err := New(Config{ClientID: "c", ClientSecret: "s", PublicURL: "http://localhost:8080", GitHubURL: gh.URL, APIURL: gh.URL, HTTP: gh.Client()})
		if err != nil {
			t.Fatal(err)
		}
		s.UseDatabase(func() Backend { return db }, plainSealer{})
		s.sessions[v] = &session{user: User{ID: 1}, expires: time.Now().Add(time.Hour)}
		withCookie := func(r *http.Request) *http.Request {
			r.AddCookie(&http.Cookie{Name: "mp_session", Value: v})
			return r
		}

		if s.Current(withCookie(httptest.NewRequest(http.MethodGet, "/", nil))) != nil {
			t.Errorf("%d-byte cookie: read as a session", len(v))
		}

		w := httptest.NewRecorder()
		s.Logout(w, withCookie(httptest.NewRequest(http.MethodPost, "/logout", nil)))
		if w.Code != http.StatusSeeOther {
			t.Errorf("%d-byte cookie: sign-out answered %d, want 303", len(v), w.Code)
		}

		state := strings.Repeat("a", 64)
		r := withCookie(httptest.NewRequest(http.MethodGet, "/auth/callback?code=x&state="+state, nil))
		r.AddCookie(&http.Cookie{Name: "mp_state", Value: state + ".Lw"})
		w = httptest.NewRecorder()
		s.Callback(w, r)
		if w.Code != http.StatusSeeOther {
			t.Errorf("%d-byte cookie: sign-in answered %d, want 303", len(v), w.Code)
		}

		if n, m := db.loads.Load(), db.deletes.Load(); n != 0 || m != 0 {
			t.Errorf("%d-byte cookie: %d database reads and %d deletes, want none", len(v), n, m)
		}
		if len(s.ended.at) != 0 {
			t.Errorf("%d-byte cookie: %d sign-outs remembered, want none", len(v), len(s.ended.at))
		}
	}

	// A well-formed one is still ended and remembered.
	db := &countBackend{memBackend: memBackend{rows: map[string]SavedSession{}}}
	s, _ := New(Config{ClientID: "c", ClientSecret: "s", PublicURL: "http://localhost:8080"})
	s.UseDatabase(func() Backend { return db }, plainSealer{})
	r := httptest.NewRequest(http.MethodPost, "/logout", nil)
	r.AddCookie(&http.Cookie{Name: "mp_session", Value: testSID})
	s.Logout(httptest.NewRecorder(), r)
	if db.deletes.Load() != 1 || !s.ended.Has(testSID, time.Now()) {
		t.Fatal("a well-formed session cookie wasn't signed out")
	}
}

// The database's "no such session" for an unknown cookie is reused for
// notFoundTTL, so the same made-up cookie costs one read a minute (#1670).
func TestUnknownSessionNotFoundRemembered(t *testing.T) {
	t.Parallel()
	s, db, clock := newUnknownTest(t)
	sid := strings.Repeat("7", idLen)
	for i := 0; i < 3; i++ {
		if s.Current(cookieRequest(sid)) != nil {
			t.Fatal("an unknown cookie is signed in")
		}
	}
	if n := db.loads.Load(); n != 1 {
		t.Fatalf("%d database reads for the same unknown cookie within a minute, want 1", n)
	}
	clock.Add(int64(notFoundTTL - time.Second))
	s.Current(cookieRequest(sid))
	if n := db.loads.Load(); n != 1 {
		t.Fatalf("%d database reads before the minute is up, want 1", n)
	}
	clock.Add(int64(time.Second))
	s.Current(cookieRequest(sid))
	if n := db.loads.Load(); n != 2 {
		t.Fatalf("%d database reads after the minute, want 2", n)
	}

	// A session saved meanwhile (e.g. on another copy) is found once the
	// answer is asked for again.
	exp := time.Unix(0, clock.Load()).Add(time.Hour)
	h := hashID(sid)
	db.mu.Lock()
	db.rows[h] = SavedSession{ID: h, User: User{Login: "octo", ID: 7}, Token: plainSealer{}.Seal(sealID(h), "gho_x"), Expires: exp}
	db.mu.Unlock()
	clock.Add(int64(notFoundTTL))
	if u := s.Current(cookieRequest(sid)); u == nil || u.Login != "octo" {
		t.Fatalf("a saved session isn't found after the minute: %v", u)
	}

}

// Signing in forgets an earlier "not found" for the new session's ID, so
// once this copy no longer keeps the session in memory (dropped to make
// room), it is read from the database again rather than refused.
func TestCallbackForgetsNotFound(t *testing.T) {
	t.Parallel()
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login/oauth/access_token":
			w.Write([]byte(`{"access_token":"gho_secret","expires_in":28800}`))
		case "/user":
			w.Write([]byte(`{"login":"octo","id":7}`))
		}
	}))
	defer gh.Close()
	s, db, clock := newUnknownTest(t)
	s.cfg.GitHubURL, s.cfg.APIURL, s.cfg.HTTP = gh.URL, gh.URL, gh.Client()
	sid := strings.Repeat("6", idLen)
	s.sessionID = func() string { return sid }
	if s.Current(cookieRequest(sid)) != nil {
		t.Fatal("an unknown cookie is signed in")
	}
	s.mu.Lock()
	remembered := s.notFound.has(hashID(sid), time.Unix(0, clock.Load()))
	s.mu.Unlock()
	if !remembered {
		t.Fatal(`the database's "not found" isn't remembered`)
	}

	state := strings.Repeat("a", idLen)
	r := httptest.NewRequest(http.MethodGet, "/auth/callback?code=x&state="+state, nil)
	r.AddCookie(&http.Cookie{Name: "mp_state", Value: state + ".Lw"})
	w := httptest.NewRecorder()
	s.Callback(w, r)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("sign-in answered %d: %s", w.Code, w.Body)
	}
	s.mu.Lock()
	clear(s.sessions) // dropped from memory, still in the database
	s.mu.Unlock()
	if u := s.Current(cookieRequest(sid)); u == nil || u.Login != "octo" {
		t.Fatalf("after signing in, the session is refused from an earlier \"not found\": %v", u)
	}
	if n := db.loads.Load(); n != 2 {
		t.Fatalf("%d database reads, want 2", n)
	}
}

// While every lookup slot is taken, refusing an unknown cookie is logged at
// most once every refusedLogEvery, with how many were refused; the slot is
// given back as soon as the database has answered.
func TestUnknownSessionRefusedIsLogged(t *testing.T) {
	t.Parallel()
	s, db, clock := newUnknownTest(t)
	var logged bytes.Buffer
	var logMu sync.Mutex
	s.cfg.Log = slog.New(slog.NewTextHandler(&lockedWriter{w: &logged, mu: &logMu}, nil))
	lines := func() []string {
		logMu.Lock()
		defer logMu.Unlock()
		var out []string
		for _, l := range strings.Split(strings.TrimSpace(logged.String()), "\n") {
			if strings.Contains(l, "too many unknown sessions") {
				out = append(out, l)
			}
		}
		return out
	}
	s.mu.Lock()
	s.unknownBusy = maxUnknownLookups // every slot taken
	s.mu.Unlock()
	for i := 0; i < 3; i++ {
		if s.Current(cookieRequest(fmt.Sprintf("%064x", i+1))) != nil {
			t.Fatal("an unknown cookie is signed in while the slots are full")
		}
	}
	if l := lines(); len(l) != 1 || !strings.Contains(l[0], "shown_signed_out=1") {
		t.Fatalf("logged %q, want one line for the first refusal", l)
	}
	clock.Add(int64(refusedLogEvery))
	s.Current(cookieRequest(fmt.Sprintf("%064x", 99)))
	if l := lines(); len(l) != 2 || !strings.Contains(l[1], "shown_signed_out=3") {
		t.Fatalf("logged %q, want a second line counting the 3 refused since", l)
	}
	if n := db.loads.Load(); n != 0 {
		t.Fatalf("%d database reads while the slots were full, want 0", n)
	}

	// A slot is given back once the database has answered, before the
	// rest of the lookup.
	s.mu.Lock()
	s.unknownBusy = 0
	s.mu.Unlock()
	s.sealer = busySealer{s: s, t: t}
	h := hashID(testSID)
	db.mu.Lock()
	db.rows[h] = SavedSession{ID: h, User: User{Login: "octo", ID: 7}, Token: []byte("x"), Expires: time.Unix(0, clock.Load()).Add(time.Hour)}
	db.mu.Unlock()
	if u := s.Current(cookieRequest(testSID)); u == nil {
		t.Fatal("a saved session isn't found")
	}
}

// busySealer checks no lookup slot is held while a token is opened. It
// runs with s.mu held, as session opens tokens.
type busySealer struct {
	s *Sessions
	t *testing.T
}

func (b busySealer) Seal(id, plain string) []byte { return []byte(plain) }

func (b busySealer) Open(id string, sealed []byte) (string, error) {
	if b.s.unknownBusy != 0 {
		b.t.Errorf("%d lookup slots held while opening the token, want 0", b.s.unknownBusy)
	}
	return string(sealed), nil
}

type lockedWriter struct {
	w  *bytes.Buffer
	mu *sync.Mutex
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// While maxUnknownLookups reads for unknown cookies run, more unknown
// cookies are answered "not signed in" at once without a read, and sessions
// known here are still rechecked and served (#1670).
func TestUnknownSessionLookupLimit(t *testing.T) {
	t.Parallel()
	s, db, clock := newUnknownTest(t)
	now := time.Unix(0, clock.Load())

	// Two sessions known here: one due for a recheck, one fresh.
	stale, fresh := strings.Repeat("1", idLen), strings.Repeat("2", idLen)
	db.mu.Lock()
	for _, sid := range []string{stale, fresh} {
		h := hashID(sid)
		db.rows[h] = SavedSession{ID: h, User: User{Login: "octo", ID: 7}, Expires: now.Add(time.Hour)}
	}
	db.mu.Unlock()
	s.sessions[stale] = &session{user: User{Login: "octo", ID: 7}, expires: now.Add(time.Hour), saved: true, checked: now.Add(-recheckAfter)}
	s.sessions[fresh] = &session{user: User{Login: "octo", ID: 7}, expires: now.Add(time.Hour), saved: true, checked: now}

	db.mu.Lock()
	db.read, db.release = make(chan struct{}), make(chan struct{})
	db.mu.Unlock()
	var wg sync.WaitGroup
	for i := 0; i < maxUnknownLookups; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if s.Current(cookieRequest(fmt.Sprintf("%064x", i+100))) != nil {
				t.Error("an unknown cookie is signed in")
			}
		}()
		<-db.read // this read holds a slot until release
	}

	// Full: more unknown cookies are answered at once, without a read.
	for i := 0; i < 20; i++ {
		if s.Current(cookieRequest(fmt.Sprintf("%064x", i+1000))) != nil {
			t.Fatal("an unknown cookie is signed in")
		}
	}
	if n := db.loads.Load(); n != maxUnknownLookups {
		t.Fatalf("%d database reads with the limit full, want %d", n, maxUnknownLookups)
	}
	s.mu.Lock()
	busy := s.unknownBusy
	s.mu.Unlock()
	if busy != maxUnknownLookups {
		t.Fatalf("%d reads running, want %d", busy, maxUnknownLookups)
	}

	// Known sessions don't wait for a slot.
	if u := s.Current(cookieRequest(fresh)); u == nil {
		t.Fatal("a fresh session known here isn't served while the limit is full")
	}
	got := make(chan *User, 1)
	go func() { got <- s.Current(cookieRequest(stale)) }()
	<-db.read // the recheck reached the database despite the full limit

	close(db.release)
	wg.Wait()
	if u := <-got; u == nil {
		t.Fatal("a session known here isn't served after its recheck")
	}
	s.mu.Lock()
	busy = s.unknownBusy
	s.mu.Unlock()
	if busy != 0 {
		t.Fatalf("%d slots still taken after the reads ended, want 0", busy)
	}
}

// The "not found" answers kept never exceed maxNotFound; expired ones go
// first, then the oldest.
func TestNotFoundBounded(t *testing.T) {
	t.Parallel()
	n := recentSet{ttl: notFoundTTL, max: maxNotFound}
	t0 := time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)
	n.add("first", t0)
	n.add("second", t0.Add(notFoundTTL/2))
	n.add("third", t0.Add(notFoundTTL)) // first has expired
	if _, ok := n.at["first"]; ok || !n.has("second", t0.Add(notFoundTTL)) {
		t.Fatal("an expired entry wasn't dropped first")
	}
	for i := 0; i < maxNotFound+500; i++ {
		n.add(fmt.Sprint(i), t0.Add(notFoundTTL))
		if len(n.at) > maxNotFound || n.order.Len() > maxNotFound {
			t.Fatalf("%d entries kept, want at most %d", len(n.at), maxNotFound)
		}
	}
	if n.has("0", t0.Add(notFoundTTL)) || !n.has(fmt.Sprint(maxNotFound+499), t0.Add(notFoundTTL)) {
		t.Fatal("past the cap, the oldest wasn't dropped first")
	}
	if n.has(fmt.Sprint(maxNotFound+499), t0.Add(2*notFoundTTL)) {
		t.Fatal("an entry outlived notFoundTTL")
	}
}

// unsavedSession signs in on a copy before it has its database, so the
// session is kept only in that copy's memory, then gives the copy the
// shared database: a session made while sessions weren't saved (#2112).
func (w *accountsWorld) unsavedSession() (*Sessions, string) {
	w.t.Helper()
	s := w.copyOf(false)
	sid := w.signIn(s)
	s.UseDatabase(func() Backend { return w.db }, plainSealer{})
	return s, sid
}

// A session not saved to the database, while sessions are kept there,
// can't send a form (such as Allow on an agent app's consent page): it
// isn't saved then (that would bring back one ended by "Sign out
// everywhere"), and the form is refused whether or not the database
// answers. Reading pages goes on as before; signing in again works
// (#2112).
func TestUnsavedSessionCantSendForms(t *testing.T) {
	t.Parallel()
	w := newAccountsWorld(t)
	a, sid := w.unsavedSession()
	if a.Current(withCookie("GET", "/", sid)) == nil {
		t.Fatal("reading a page with an unsaved session stopped working")
	}
	if a.Current(withCookie("POST", "/oauth/authorize", sid)) != nil {
		t.Fatal("a form was taken from a session not saved to the database")
	}
	w.db.mu.Lock()
	w.db.fail = true
	w.db.mu.Unlock()
	if a.Current(withCookie("POST", "/oauth/authorize", sid)) != nil {
		t.Fatal("a form was taken from an unsaved session while the database was down")
	}
	w.db.mu.Lock()
	w.db.fail = false
	rows := len(w.db.rows)
	w.db.mu.Unlock()
	if rows != 0 {
		t.Fatalf("%d sessions saved, want none: an unsaved session is never saved later", rows)
	}
	if a.Current(withCookie("POST", "/oauth/authorize", sid)) != nil {
		t.Fatal("a form was taken from an unsaved session once the database answered")
	}
	// Signing in again makes a saved session, which can send forms.
	again := w.signIn(a)
	if a.Current(withCookie("POST", "/oauth/authorize", again)) == nil {
		t.Fatal("a form was refused after signing in again")
	}
}

// "Sign out everywhere" on another copy can't reach a session kept only in
// one copy's memory; that copy refuses a form sent with it (#2112).
func TestUnsavedSessionRefusedAfterSignOutEverywhere(t *testing.T) {
	t.Parallel()
	w := newAccountsWorld(t)
	a, stolen := w.unsavedSession()
	a.mu.Lock()
	made := a.sessions[stolen].created
	a.mu.Unlock()
	saves := &endedBackend{memBackend: w.db}
	a.UseDatabase(func() Backend { return saves }, plainSealer{})
	w.advance(time.Second)
	b := w.copyOf(true)
	if rec := everywhere(b, w.signIn(b)); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != SignedOutEverywherePath {
		t.Fatalf("sign out everywhere: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	// The case this test is for: "Sign out everywhere" ran after the
	// unsaved session was made, so saving it now would bring it back.
	w.db.mu.Lock()
	ended := w.db.endedAt
	w.db.mu.Unlock()
	if ended.IsZero() || made.After(ended) {
		t.Fatalf("signed out everywhere at %v, the session was made at %v: want after it", ended, made)
	}
	w.advance(time.Second)
	if a.Current(withCookie("POST", "/oauth/authorize", stolen)) != nil {
		t.Fatal("a form was taken from an unsaved session after sign out everywhere on another copy")
	}
	if a.Current(withCookie("POST", "/oauth/authorize", stolen)) != nil {
		t.Fatal("a second form was taken from it")
	}
	if got := saves.tried(); len(got) != 0 {
		t.Fatalf("the ended session was offered to the database %d times: it must never be saved again", len(got))
	}
	w.db.mu.Lock()
	rows := len(w.db.rows)
	w.db.mu.Unlock()
	if rows != 0 {
		t.Fatalf("%d sessions in the database after sign out everywhere", rows)
	}
	// Signing in again on that copy makes a new session, saved and able
	// to send forms.
	again := w.signIn(a)
	if a.Current(withCookie("POST", "/oauth/authorize", again)) == nil {
		t.Fatal("a form was refused after signing in again")
	}
}

// A sign-in the database refuses because the account signed out
// everywhere at that moment (another copy's clock ahead, #2123) gets no
// session and says to sign in again, not that the database is down.
func TestSignInRefusedWhenSignedOutSince(t *testing.T) {
	t.Parallel()
	w := newAccountsWorld(t)
	s := w.copyOf(false)
	w.db.mu.Lock()
	w.db.endedAt = w.clock().Add(time.Minute) // another copy, its clock ahead
	w.db.mu.Unlock()
	s.UseDatabase(func() Backend { return w.db }, plainSealer{})
	state := randomID()
	r := httptest.NewRequest(http.MethodGet, "/auth/callback?code=x&state="+state, nil)
	r.AddCookie(&http.Cookie{Name: "mp_state", Value: state + ".L2FjY291bnQ"})
	rec := httptest.NewRecorder()
	s.Callback(rec, r)
	if rec.Code != http.StatusConflict || strings.TrimSpace(rec.Body.String()) != MsgSignedOutSince {
		t.Fatalf("%d %q, want %d %q", rec.Code, rec.Body, http.StatusConflict, MsgSignedOutSince)
	}
	if !strings.Contains(MsgSignedOutSince, "in a minute") {
		t.Fatalf("%q: copies' clocks can differ by more than a few seconds; say to sign in again in a minute", MsgSignedOutSince)
	}
	for _, c := range rec.Result().Cookies() {
		if c.Name == "mp_session" && c.Value != "" {
			t.Fatal("a session cookie was set")
		}
	}
}

// endedBackend is memBackend recording each session offered to
// SaveSignIn.
type endedBackend struct {
	*memBackend
	mu      sync.Mutex
	offered []SavedSession
}

func (e *endedBackend) SaveSignIn(ctx context.Context, s SavedSession, n int) (int64, error) {
	e.mu.Lock()
	e.offered = append(e.offered, s)
	e.mu.Unlock()
	return e.memBackend.SaveSignIn(ctx, s, n)
}

// tried are the sessions offered to SaveSignIn made at or before the last
// "Sign out everywhere".
func (e *endedBackend) tried() []SavedSession {
	e.memBackend.mu.Lock()
	ended := e.memBackend.endedAt
	e.memBackend.mu.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []SavedSession
	for _, s := range e.offered {
		if !s.Created.After(ended) {
			out = append(out, s)
		}
	}
	return out
}

// Without a database, sessions live in memory only and send forms as
// before (#2112 changes nothing there).
func TestFormsWithoutDatabaseUnchanged(t *testing.T) {
	t.Parallel()
	w := newAccountsWorld(t)
	s := w.copyOf(false)
	sid := w.signIn(s)
	if s.Current(withCookie("POST", "/oauth/authorize", sid)) == nil {
		t.Fatal("a form was refused on a server without a database")
	}
}

// refusal is why Check refuses r a session (NotRefused when it has one).
func refusal(s *Sessions, r *http.Request) Refusal {
	_, why := s.Check(r)
	return why
}

// #2148: a form sent with a session not saved to the database is refused
// without a database read, unless the reason is asked for (Check); that
// read takes a slot of the unknown sessions' cap, and with none free it
// isn't made.
func TestUnsavedFormReadsDatabaseOnlyForReason(t *testing.T) {
	t.Parallel()
	w := newAccountsWorld(t)
	s := w.copyOf(false)
	sid := w.signIn(s)
	db := &countBackend{memBackend: memBackend{rows: map[string]SavedSession{}}}
	s.UseDatabase(func() Backend { return db }, plainSealer{})
	form := withCookie("POST", "/oauth/authorize", sid)

	if s.Current(form) != nil || s.session(form) != nil {
		t.Fatal("a form was taken from a session not saved to the database")
	}
	if n := db.loads.Load(); n != 0 {
		t.Fatalf("%d database reads without the reason asked for, want 0", n)
	}
	if u, why := s.Check(form); u != nil || why != RefusedUnsaved {
		t.Fatalf("Check: %v, %v, want nil, RefusedUnsaved", u, why)
	}
	if n := db.loads.Load(); n != 1 {
		t.Fatalf("%d database reads for the reason, want 1", n)
	}
	s.mu.Lock()
	s.unknownBusy = maxUnknownLookups // every slot taken
	s.mu.Unlock()
	if u, why := s.Check(form); u != nil || why != RefusedOutage {
		t.Fatalf("Check with every slot taken: %v, %v, want nil, RefusedOutage", u, why)
	}
	if n := db.loads.Load(); n != 1 {
		t.Fatalf("%d database reads with every slot taken, want still 1", n)
	}
	s.mu.Lock()
	s.unknownBusy = maxUnknownLookups - 1
	s.mu.Unlock()
	if _, why := s.Check(form); why != RefusedUnsaved {
		t.Fatalf("Check with a slot free: %v, want RefusedUnsaved", why)
	}
	s.mu.Lock()
	if s.unknownBusy != maxUnknownLookups-1 {
		t.Errorf("the slot wasn't given back: %d busy, want %d", s.unknownBusy, maxUnknownLookups-1)
	}
	s.mu.Unlock()
	if s.Current(withCookie("GET", "/", sid)) == nil {
		t.Fatal("reading a page with an unsaved session stopped working")
	}
}

// #2133: Check says why a form gets no session, so the consent page's
// Allow says what to do next: sign in again (a session not saved to the
// database), try again in a minute (the database doesn't answer, while
// pages still read), or start again (ended). It lets nothing through.
func TestCheckSaysWhy(t *testing.T) {
	t.Parallel()
	w := newAccountsWorld(t)
	form := func(sid string) *http.Request { return withCookie("POST", "/oauth/authorize", sid) }

	a, unsaved := w.unsavedSession()
	if got := refusal(a, form(unsaved)); got != RefusedUnsaved {
		t.Fatalf("unsaved session: %v, want RefusedUnsaved", got)
	}

	saved := w.signIn(a)
	if got := refusal(a, form(saved)); got != NotRefused {
		t.Fatalf("saved session: %v, want NotRefused", got)
	}
	w.db.mu.Lock()
	w.db.fail = true
	w.db.mu.Unlock()
	if a.Current(withCookie("GET", "/", saved)) == nil {
		t.Fatal("pages stopped reading during an outage within OutageMax")
	}
	if a.Current(form(saved)) != nil {
		t.Fatal("a form was taken while the database was down")
	}
	if got := refusal(a, form(saved)); got != RefusedOutage {
		t.Fatalf("database down: %v, want RefusedOutage", got)
	}
	if got := refusal(w.copyOf(true), form(saved)); got != RefusedOutage {
		t.Fatalf("database down, session unknown on this copy: %v, want RefusedOutage", got)
	}
	w.db.mu.Lock()
	w.db.fail = false
	w.db.mu.Unlock()

	if rec := everywhere(a, saved); rec.Code != http.StatusSeeOther {
		t.Fatalf("sign out everywhere: %d", rec.Code)
	}
	if got := refusal(a, form(saved)); got != RefusedEnded {
		t.Fatalf("signed out: %v, want RefusedEnded", got)
	}
	if got := refusal(a, httptest.NewRequest("POST", "/oauth/authorize", nil)); got != RefusedEnded {
		t.Fatalf("no cookie: %v, want RefusedEnded", got)
	}
	if got := refusal(w.copyOf(false), form(randomID())); got != RefusedEnded {
		t.Fatalf("unknown session without a database: %v, want RefusedEnded", got)
	}
}

// #2161: a slot wanted only to say why Allow was refused, with none free,
// is logged with what that person was told (try again in a minute), apart
// from unknown cookies shown as signed out.
func TestExplainRefusedIsLoggedApart(t *testing.T) {
	t.Parallel()
	w := newAccountsWorld(t)
	s := w.copyOf(false)
	sid := w.signIn(s)
	var logged bytes.Buffer
	var logMu sync.Mutex
	s.cfg.Log = slog.New(slog.NewTextHandler(&lockedWriter{w: &logged, mu: &logMu}, nil))
	db := &countBackend{memBackend: memBackend{rows: map[string]SavedSession{}}}
	s.UseDatabase(func() Backend { return db }, plainSealer{})
	s.mu.Lock()
	s.unknownBusy = maxUnknownLookups // every slot taken
	s.mu.Unlock()

	if _, why := s.Check(withCookie("POST", "/oauth/authorize", sid)); why != RefusedOutage {
		t.Fatalf("Check with every slot taken: %v, want RefusedOutage", why)
	}
	s.Current(cookieRequest(fmt.Sprintf("%064x", 1))) // an unknown cookie
	logMu.Lock()
	out := logged.String()
	logMu.Unlock()
	var explain, unknown string
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		switch {
		case strings.Contains(l, "told_try_again="):
			explain = l
		case strings.Contains(l, "shown_signed_out="):
			unknown = l
		}
	}
	if !strings.Contains(explain, "told_try_again=1") || !strings.Contains(explain, "try again in a minute") || strings.Contains(explain, "signed out") {
		t.Errorf("refused Allow logged %q, want its own line counting told_try_again=1", explain)
	}
	if !strings.Contains(unknown, "shown_signed_out=1") {
		t.Errorf("unknown cookie logged %q, want shown_signed_out=1 (its own count)", unknown)
	}
}

// panicBackend panics on reading a session, as a broken backend might.
type panicBackend struct{ memBackend }

func (*panicBackend) LoadSignIn(context.Context, string, time.Time) (SavedSession, bool, error) {
	panic("backend broke")
}

// #2161: a panic in the database read of an unknown cookie still gives its
// lookup slot back.
func TestUnknownLookupPanicGivesSlotBack(t *testing.T) {
	t.Parallel()
	s, _, _ := newUnknownTest(t)
	s.UseDatabase(func() Backend { return &panicBackend{memBackend: memBackend{rows: map[string]SavedSession{}}} }, plainSealer{})
	panicked := func() (p any) {
		defer func() { p = recover() }()
		s.Current(cookieRequest(fmt.Sprintf("%064x", 5)))
		return nil
	}()
	if panicked == nil {
		t.Fatal("the database read didn't panic: the test checks nothing")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.unknownBusy != 0 {
		t.Fatalf("%d lookup slots held after a panicking read, want 0", s.unknownBusy)
	}
}
