package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// startedBackend records when each saved session's sign-in began.
type startedBackend struct {
	*memBackend
	started []time.Time
}

func (b *startedBackend) SaveSignIn(ctx context.Context, s SavedSession, n int) (int64, error) {
	b.started = append(b.started, s.Started)
	return b.memBackend.SaveSignIn(ctx, s, n)
}

// #2102: "Sign out everywhere" ends sign-ins in progress: the state
// cookie carries when the sign-in began (signed), the database is told
// it, and this browser's own state cookie goes. A cookie from before
// that has no start is taken as begun as early as it could have.
func TestSignInsInProgressEndOnSignOutEverywhere(t *testing.T) {
	t.Parallel()
	w := newAccountsWorld(t)
	a := w.copyOf(true)
	db := &startedBackend{memBackend: w.db}
	a.UseDatabase(func() Backend { return db }, plainSealer{})

	began := w.clock()
	login := httptest.NewRecorder()
	a.Login(login, httptest.NewRequest(http.MethodGet, "/login/github?next=%2Faccount", nil))
	var state string
	for _, c := range login.Result().Cookies() {
		if c.Name == "mp_state" {
			state = c.Value
		}
	}
	id, _, _ := strings.Cut(state, ".")
	w.advance(time.Minute)
	r := httptest.NewRequest(http.MethodGet, "/auth/callback?code=x&state="+id, nil)
	r.AddCookie(&http.Cookie{Name: "mp_state", Value: state})
	rec := httptest.NewRecorder()
	a.Callback(rec, r)
	if rec.Code != http.StatusSeeOther || len(db.started) != 1 || !db.started[0].Equal(time.UnixMicro(began.UnixMicro())) {
		t.Fatalf("sign-in: %d, began %v, want %v", rec.Code, db.started, began)
	}
	var sid string
	for _, c := range rec.Result().Cookies() {
		if c.Name == "mp_session" {
			sid = c.Value
		}
	}

	// A cookie without a start (made before #2102).
	w.signIn(a)
	if got, want := db.started[1], w.clock().Add(-stateTTL); !got.Equal(want) {
		t.Fatalf("a cookie without a start: began %v, want %v", got, want)
	}

	out := everywhere(a, sid)
	if out.Code != http.StatusSeeOther || out.Header().Get("Location") != SignedOutEverywherePath {
		t.Fatalf("sign out everywhere: %d %s", out.Code, out.Header().Get("Location"))
	}
	cleared := map[string]bool{}
	for _, c := range out.Result().Cookies() {
		if c.MaxAge < 0 {
			cleared[c.Name] = true
		}
	}
	if !cleared["mp_session"] || !cleared["mp_state"] {
		t.Fatalf("cookies cleared %v, want the session and the sign-in in progress", cleared)
	}
}

// #2102: with a sign-in too old, "Sign out everywhere" sends the browser
// back to the account page saying why.
func TestSignOutEverywhereTooOldSaysWhy(t *testing.T) {
	t.Parallel()
	w := newAccountsWorld(t)
	a := w.copyOf(true)
	sid := w.signIn(a)
	w.advance(FreshSignIn)
	if rec := everywhere(a, sid); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != SignInAgainPath {
		t.Fatalf("with an old sign-in: %d %s, want %s", rec.Code, rec.Header().Get("Location"), SignInAgainPath)
	}
}

// #2102: sessions past their idle end are dropped from memory, not kept
// until room is needed.
func TestPruneDropsIdleSessions(t *testing.T) {
	t.Parallel()
	w := newAccountsWorld(t)
	a := w.copyOf(false)
	w.signIn(a)
	w.advance(idleTTL + time.Second)
	w.signIn(a) // signing in prunes
	a.mu.Lock()
	n := len(a.sessions)
	a.mu.Unlock()
	if n != 1 {
		t.Fatalf("%d sessions kept, want only the new one", n)
	}
}

// identityBackend is a Backend that ends sign-ins knowing the identity.
type identityBackend struct {
	*memBackend
	ended []Identity
}

func (b *identityBackend) EndIdentitySignIns(ctx context.Context, account int64, id Identity, now time.Time) (EndedSignIns, error) {
	b.ended = append(b.ended, id)
	user, _ := strconv.ParseInt(id.Subject, 10, 64)
	return b.memBackend.EndAccountSignIns(ctx, account, user, now)
}

// #2102: signing out everywhere hands the database the identity with
// this server's GitHub address, so an account it has to make isn't
// guessed onto github.com.
func TestSignOutEverywherePassesTheIdentity(t *testing.T) {
	t.Parallel()
	w := newAccountsWorld(t)
	a := w.copyOf(true)
	db := &identityBackend{memBackend: w.db}
	a.UseDatabase(func() Backend { return db }, plainSealer{})
	sid := w.signIn(a)
	if rec := everywhere(a, sid); rec.Code != http.StatusSeeOther {
		t.Fatalf("sign out everywhere: %d", rec.Code)
	}
	if len(db.ended) != 1 || db.ended[0] != (Identity{Provider: ProviderGitHub, Issuer: w.gh.URL, Subject: "7", Display: "octo"}) {
		t.Fatalf("identity %+v, want octo on %s", db.ended, w.gh.URL)
	}
}

// #3249: SignOutBrowser ends only one of the account's own browser
// sign-ins: on this copy at once, on another at its next check. Another
// account's sign-in, one already ended, a made-up ID and the browser
// asking are refused with nothing ended; so is any sign-in while the
// database can't be read.
func TestSignOutBrowser(t *testing.T) {
	t.Parallel()
	w := newAccountsWorld(t)
	a, b := w.copyOf(true), w.copyOf(true)
	one, two, three := w.signIn(a), w.signIn(a), w.signIn(b)
	ctx := context.Background()
	post := func(sid string) *http.Request { return withCookie(http.MethodPost, "/account/sign-out-browser", sid) }

	// Someone else's sign-in, kept in the same database.
	theirs := randomID()
	w.db.mu.Lock()
	w.db.rows[hashID(theirs)] = SavedSession{ID: hashID(theirs), User: User{ID: 8, Login: "hubot", AccountID: 999},
		Created: w.now, Expires: w.now.Add(time.Hour), IdleUntil: w.now.Add(time.Hour), Device: "Chrome on Mac"}
	w.db.mu.Unlock()
	for name, id := range map[string]string{
		"someone else's": hashID(theirs),
		"made up":        hashID(randomID()),
		"not a hash":     "chrome",
		"a raw ID":       "", // filled below: the cookie value, not its hash
	} {
		if name == "a raw ID" {
			id = two
		}
		if _, err := a.SignOutBrowser(ctx, post(one), id); !errors.Is(err, ErrNoSuchSignIn) {
			t.Errorf("%s: %v, want ErrNoSuchSignIn", name, err)
		}
	}
	if _, err := a.SignOutBrowser(ctx, post(one), hashID(one)); !errors.Is(err, ErrThisBrowser) {
		t.Errorf("this browser: %v, want ErrThisBrowser", err)
	}
	if _, err := a.SignOutBrowser(ctx, httptest.NewRequest(http.MethodPost, "/", nil), hashID(two)); !errors.Is(err, ErrNotSignedIn) {
		t.Errorf("not signed in: %v, want ErrNotSignedIn", err)
	}
	w.db.mu.Lock()
	w.db.fail = true
	w.db.mu.Unlock()
	if _, err := a.SignOutBrowser(ctx, post(one), hashID(two)); err == nil {
		t.Error("database down: no error")
	}
	w.db.mu.Lock()
	w.db.fail = false
	_, kept := w.db.rows[hashID(theirs)]
	n := len(w.db.rows)
	w.db.mu.Unlock()
	if !kept || n != 4 {
		t.Fatalf("a refusal ended a sign-in: %d left, someone else's kept %v", n, kept)
	}
	if a.Current(withCookie("GET", "/", two)) == nil {
		t.Fatal("a refusal signed out the other browser")
	}

	// The other browser on this copy: it ends here at once, the rest stay.
	got, err := a.SignOutBrowser(ctx, post(one), hashID(two))
	if err != nil || got.ID != hashID(two) || got.Connector {
		t.Fatalf("sign out the other browser: %+v %v", got, err)
	}
	if a.Current(withCookie("GET", "/", two)) != nil {
		t.Fatal("the browser signed out still works on this copy")
	}
	if a.Current(withCookie("GET", "/", one)) == nil || b.Current(withCookie("GET", "/", three)) == nil {
		t.Fatal("signing out one browser ended another")
	}
	if _, err := a.SignOutBrowser(ctx, post(one), hashID(two)); !errors.Is(err, ErrNoSuchSignIn) {
		t.Errorf("again: %v, want ErrNoSuchSignIn", err)
	}

	// A browser signed in on the other copy: that copy stops taking it at
	// its next check, and a restart doesn't bring it back.
	if _, err := a.SignOutBrowser(ctx, post(one), hashID(three)); err != nil {
		t.Fatal(err)
	}
	w.advance(recheckAfter)
	if b.Current(withCookie("GET", "/", three)) != nil || w.copyOf(true).Current(withCookie("GET", "/", three)) != nil {
		t.Fatal("the browser signed out on another copy still works there after its next check")
	}
	w.db.mu.Lock()
	_, kept = w.db.rows[hashID(theirs)]
	w.db.mu.Unlock()
	if !kept {
		t.Fatal("someone else's sign-in ended")
	}

	// Without a database: refused.
	mem := w.copyOf(false)
	sid := w.signIn(mem)
	if _, err := mem.SignOutBrowser(ctx, post(sid), hashID(one)); !errors.Is(err, ErrNoDatabase) {
		t.Errorf("no database: %v, want ErrNoDatabase", err)
	}
}

// #4407: SignOutBrowser records the sign-out before it lets go of the
// sessions' lock, so a read of the database that began before the
// sign-out and ends during it can't put the browser's session back. The
// test holds the sign-out record's lock from the moment the row is
// deleted: once the sign-out waits for it, the session must not be gone
// from memory with the sessions' lock free (a read ending then would put
// it back), and the read let go afterwards answers signed out.
func TestSignOutBrowserRacingReadStaysOut(t *testing.T) {
	t.Parallel()
	w := newAccountsWorld(t)
	db := &gateDeleteBackend{memBackend: w.db, deleting: make(chan struct{}), proceed: make(chan struct{})}
	a := w.copyOf(false)
	a.UseDatabase(func() Backend { return db }, plainSealer{})
	one, two := w.signIn(a), w.signIn(a)
	w.advance(recheckAfter + time.Second) // the next visit reads the database

	// A visit of the other browser reads its row, still there, and waits.
	w.db.mu.Lock()
	w.db.read, w.db.release = make(chan struct{}), make(chan struct{})
	release := w.db.release
	w.db.mu.Unlock()
	got := make(chan *User, 1)
	go func() { got <- a.Current(withCookie(http.MethodGet, "/", two)) }()
	<-w.db.read
	w.db.mu.Lock()
	w.db.read = nil
	w.db.mu.Unlock()

	// Browser one signs browser two out meanwhile.
	type result struct {
		in  SignIn
		err error
	}
	done := make(chan result, 1)
	go func() {
		in, err := a.SignOutBrowser(context.Background(), withCookie(http.MethodPost, "/account/sign-out-browser", one), hashID(two))
		done <- result{in, err}
	}()
	<-db.deleting
	a.ended.mu.Lock()
	held := true
	unlock := func() {
		if held {
			held = false
			a.ended.mu.Unlock()
		}
	}
	defer unlock()
	close(db.proceed)
	for !waitsOnMutex("(*Sessions).SignOutBrowser", "created by github.com/mergepace/mergepace/internal/auth.TestSignOutBrowserRacingReadStaysOut") {
		runtime.Gosched()
	}
	if a.mu.TryLock() {
		_, kept := a.sessions[two]
		a.mu.Unlock()
		if !kept {
			t.Error("the session left memory and the lock was let go before its sign-out was recorded: a read ending now puts it back")
		}
	}
	unlock()
	if r := <-done; r.err != nil || r.in.ID != hashID(two) {
		t.Fatalf("sign out the other browser: %+v %v", r.in, r.err)
	}
	close(release)
	if u := <-got; u != nil {
		t.Fatal("a read that began before the sign-out answered signed in")
	}
	if a.Current(withCookie(http.MethodGet, "/", two)) != nil {
		t.Fatal("the browser signed out works again after a read raced the sign-out")
	}
}

// gateDeleteBackend is memBackend whose DeleteSignIn says it was called
// (deleting) and returns only once proceed is closed.
type gateDeleteBackend struct {
	*memBackend
	deleting, proceed chan struct{}
}

func (g *gateDeleteBackend) DeleteSignIn(ctx context.Context, id string) error {
	err := g.memBackend.DeleteSignIn(ctx, id)
	close(g.deleting)
	<-g.proceed
	return err
}

// waitsOnMutex reports whether a goroutine whose stack has each of fns
// is parked waiting for a sync.Mutex.
func waitsOnMutex(fns ...string) bool {
	buf := make([]byte, 1<<16)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, 2*len(buf))
	}
	for _, g := range strings.Split(string(buf), "\n\n") {
		header, _, _ := strings.Cut(g, "\n")
		if !strings.Contains(header, "[sync.Mutex.Lock") {
			continue
		}
		all := true
		for _, fn := range fns {
			all = all && strings.Contains(g, fn)
		}
		if all {
			return true
		}
	}
	return false
}

// appsBackend is memBackend with agent app sign-ins (connectors'), by
// their ID (SignIn.ID), each of the account and code host user it holds.
type appsBackend struct {
	*memBackend
	apps map[string]appRow
}

type appRow struct {
	account, user int64
	app           string
	ended         bool
}

func (b *appsBackend) EndConnectorSignIn(_ context.Context, account, user int64, id string, _ time.Time) (SignIn, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.fail {
		return SignIn{}, false, errors.New("down")
	}
	a, ok := b.apps[id]
	if !ok || a.ended || !((account != 0 && a.account == account) || a.user == user) {
		return SignIn{}, false, nil
	}
	a.ended = true
	b.apps[id] = a
	return SignIn{ID: id, Where: a.app}, true, nil
}

// #3554: DisconnectApp ends only one of the account's own agent app
// sign-ins: another account's, an unknown one, one ended already, a
// browser's and anything not shaped like an ID are refused with nothing
// ended; so is any while the database can't answer, or without a
// database that can end one app. The browser and the other apps stay.
func TestDisconnectApp(t *testing.T) {
	t.Parallel()
	w := newAccountsWorld(t)
	db := &appsBackend{memBackend: w.db, apps: map[string]appRow{}}
	a := w.copyOf(false)
	a.UseDatabase(func() Backend { return db }, plainSealer{})
	one := w.signIn(a)
	me := a.Current(withCookie("GET", "/", one))
	if me == nil {
		t.Fatal("not signed in")
	}
	claude, cursor, theirs := hashID("g-claude"), hashID("g-cursor"), hashID("g-theirs")
	db.mu.Lock()
	db.apps[claude] = appRow{account: me.AccountID, user: me.ID, app: "Claude"}
	db.apps[cursor] = appRow{account: me.AccountID, user: me.ID, app: "Cursor"}
	db.apps[theirs] = appRow{account: 999, user: 8, app: "Claude"}
	db.mu.Unlock()
	ctx := context.Background()
	post := func(sid string) *http.Request { return withCookie(http.MethodPost, "/account/sign-out-browser", sid) }
	ended := func(id string) bool {
		db.mu.Lock()
		defer db.mu.Unlock()
		return db.apps[id].ended
	}

	for name, id := range map[string]string{
		"someone else's": theirs,
		"made up":        hashID("g-none"),
		"not a hash":     "Claude",
		"a raw grant ID": "g-claude",
		"a browser's":    hashID(one),
	} {
		if _, err := a.DisconnectApp(ctx, post(one), id); !errors.Is(err, ErrNoSuchSignIn) {
			t.Errorf("%s: %v, want ErrNoSuchSignIn", name, err)
		}
	}
	if _, err := a.DisconnectApp(ctx, httptest.NewRequest(http.MethodPost, "/", nil), claude); !errors.Is(err, ErrNotSignedIn) {
		t.Errorf("not signed in: %v, want ErrNotSignedIn", err)
	}
	db.mu.Lock()
	db.fail = true
	db.mu.Unlock()
	if _, err := a.DisconnectApp(ctx, post(one), claude); err == nil || errors.Is(err, ErrNoSuchSignIn) {
		t.Errorf("database down: %v, want its error", err)
	}
	db.mu.Lock()
	db.fail = false
	db.mu.Unlock()
	if ended(claude) || ended(cursor) || ended(theirs) {
		t.Fatal("a refusal ended an app")
	}

	got, err := a.DisconnectApp(ctx, post(one), claude)
	if err != nil || got.Where != "Claude" || !got.Connector || got.ID != claude {
		t.Fatalf("disconnect Claude: %+v %v", got, err)
	}
	if !ended(claude) || ended(cursor) || ended(theirs) {
		t.Fatal("not that app only")
	}
	if a.Current(withCookie("GET", "/", one)) == nil {
		t.Fatal("disconnecting an app signed the browser out")
	}
	if _, err := a.DisconnectApp(ctx, post(one), claude); !errors.Is(err, ErrNoSuchSignIn) {
		t.Errorf("again: %v, want ErrNoSuchSignIn", err)
	}

	// A database that can't end one app (fail closed), and none.
	plain := w.copyOf(true)
	sid := w.signIn(plain)
	if _, err := plain.DisconnectApp(ctx, post(sid), cursor); !errors.Is(err, ErrNoDatabase) {
		t.Errorf("a database without it: %v, want ErrNoDatabase", err)
	}
	mem := w.copyOf(false)
	sid = w.signIn(mem)
	if _, err := mem.DisconnectApp(ctx, post(sid), cursor); !errors.Is(err, ErrNoDatabase) {
		t.Errorf("no database: %v, want ErrNoDatabase", err)
	}
	if ended(cursor) {
		t.Fatal("a refusal ended Cursor")
	}
}

// #5800: a session signed in only through a company signs out its
// account's other browsers and disconnects its account's agent apps,
// found by Mergepace's account ID: never another account's, a company
// one (whose rows have no GitHub user either) or a GitHub one, and never
// this browser. SignIns lists its account's sign-ins only.
func TestCompanyOnlySignOutBrowserAndApp(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	mem := &memBackend{rows: map[string]SavedSession{}}
	db := &appsBackend{memBackend: mem, apps: map[string]appRow{}}
	s, err := New(Config{ClientID: "c", ClientSecret: "s", PublicURL: "http://localhost:8080", Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	s.UseDatabase(func() Backend { return db }, plainSealer{})
	signIn := func(subject string) string {
		t.Helper()
		a := acmeSignIn(now)
		a.Identity.Subject = subject
		w := httptest.NewRecorder()
		if err := s.SignInAccount(w, httptest.NewRequest(http.MethodGet, "/auth/company/callback", nil), a); err != nil {
			t.Fatal(err)
		}
		for _, c := range w.Result().Cookies() {
			if c.Name == "mp_session" && ValidID(c.Value) {
				return c.Value
			}
		}
		t.Fatal("no session cookie")
		return ""
	}
	mine, myOther, theirs := signIn("oid-1"), signIn("oid-1"), signIn("oid-2")
	me := s.Account(withCookie(http.MethodGet, "/", mine))
	if me == nil || me.ID != 0 || me.AccountID == 0 {
		t.Fatalf("company-only account: %+v", me)
	}
	if them := s.Account(withCookie(http.MethodGet, "/", theirs)); them == nil || them.AccountID == me.AccountID {
		t.Fatalf("the other company account: %+v", them)
	}
	// A GitHub account's browser in the same database.
	gh := randomID()
	mem.mu.Lock()
	mem.rows[hashID(gh)] = SavedSession{ID: hashID(gh), User: User{ID: 8, Login: "hubot", AccountID: 999},
		Created: now, Expires: now.Add(time.Hour), IdleUntil: now.Add(time.Hour)}
	mem.mu.Unlock()
	app, theirApp, ghApp := hashID("g-mine"), hashID("g-theirs"), hashID("g-hubot")
	db.mu.Lock()
	db.apps[app] = appRow{account: me.AccountID, user: 5, app: "Claude"}
	db.apps[theirApp] = appRow{account: me.AccountID + 1, user: 0, app: "Claude"}
	db.apps[ghApp] = appRow{account: 999, user: 8, app: "Cursor"}
	db.mu.Unlock()
	ctx := context.Background()
	post := func(sid string) *http.Request { return withCookie(http.MethodPost, "/account/sign-out-browser", sid) }

	list, err := s.SignIns(ctx, withCookie(http.MethodGet, "/account", mine))
	if err != nil || len(list) != 2 {
		t.Fatalf("SignIns: %+v %v, want this browser and the other", list, err)
	}
	for _, si := range list {
		if si.ID != hashID(mine) && si.ID != hashID(myOther) {
			t.Fatalf("SignIns listed another account's sign-in: %+v", si)
		}
	}

	for name, id := range map[string]string{"another company account's": hashID(theirs), "a GitHub account's": hashID(gh)} {
		if _, err := s.SignOutBrowser(ctx, post(mine), id); !errors.Is(err, ErrNoSuchSignIn) {
			t.Errorf("%s browser: %v, want ErrNoSuchSignIn", name, err)
		}
	}
	for name, id := range map[string]string{"another company account's": theirApp, "a GitHub account's": ghApp} {
		if _, err := s.DisconnectApp(ctx, post(mine), id); !errors.Is(err, ErrNoSuchSignIn) {
			t.Errorf("%s app: %v, want ErrNoSuchSignIn", name, err)
		}
	}
	if _, err := s.SignOutBrowser(ctx, post(mine), hashID(mine)); !errors.Is(err, ErrThisBrowser) {
		t.Errorf("this browser: %v, want ErrThisBrowser", err)
	}
	mem.mu.Lock()
	n := len(mem.rows)
	mem.mu.Unlock()
	db.mu.Lock()
	appsEnded := db.apps[app].ended || db.apps[theirApp].ended || db.apps[ghApp].ended
	db.mu.Unlock()
	if n != 4 || appsEnded || s.Account(withCookie(http.MethodGet, "/", theirs)) == nil {
		t.Fatalf("a refusal ended a sign-in: %d left, an app ended %v", n, appsEnded)
	}

	got, err := s.SignOutBrowser(ctx, post(mine), hashID(myOther))
	if err != nil || got.ID != hashID(myOther) {
		t.Fatalf("sign out the other browser: %+v %v", got, err)
	}
	if s.Account(withCookie(http.MethodGet, "/", myOther)) != nil {
		t.Fatal("the browser signed out still works")
	}
	if s.Account(withCookie(http.MethodGet, "/", mine)) == nil || s.Account(withCookie(http.MethodGet, "/", theirs)) == nil {
		t.Fatal("signing out one browser ended another")
	}
	if got, err := s.DisconnectApp(ctx, post(mine), app); err != nil || got.Where != "Claude" {
		t.Fatalf("disconnect the account's app: %+v %v", got, err)
	}
	db.mu.Lock()
	defer db.mu.Unlock()
	if !db.apps[app].ended || db.apps[theirApp].ended || db.apps[ghApp].ended {
		t.Fatal("not that app only")
	}
}
