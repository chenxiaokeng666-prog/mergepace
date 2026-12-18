package oauth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// allowAs answers the consent page with Allow on s, for the app client
// (sealed by any copy) and the PKCE verifier v, and returns the code it
// sends back to the app ("" when refused) with the answer.
func allowAs(t *testing.T, s *Server, client, v string) (string, *httptest.ResponseRecorder) {
	t.Helper()
	return decideAs(t, s, client, v, "allow")
}

// decideAs sends the consent form with decision (allow or deny).
func decideAs(t *testing.T, s *Server, client, v, decision string) (string, *httptest.ResponseRecorder) {
	t.Helper()
	sum := sha256.Sum256([]byte(v))
	form := url.Values{"client_id": {client}, "redirect_uri": {"https://app.example/cb"}, "response_type": {"code"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}, "decision": {decision}}
	req := httptest.NewRequest(http.MethodPost, "/oauth/authorize", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", s.Issuer)
	w := httptest.NewRecorder()
	s.approve(w, req)
	if w.Code != http.StatusFound {
		return "", w
	}
	loc, err := url.Parse(w.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	return loc.Query().Get("code"), w
}

// #2096: Allow reads the sign-out mark, then checks the session again, so
// signing out everywhere between the first check and the mark is caught.
// A mark that can't be read refuses Allow (try again), as a database
// without marks does.
func TestAllowNeedsTheSignOutMark(t *testing.T) {
	t.Parallel()
	db := newMemBackend()
	now := time.Now()
	var live atomic.Bool
	live.Store(true)
	a, _ := skewedCopies(db, now, &live)
	client, _ := a.seal(sealed{Kind: "client", ID: randomID(), URIs: []string{"https://app.example/cb"}})
	v := strings.Repeat("v", 43)

	db.onMark = func() {
		live.Store(false)
		db.signOut(1, now)
	}
	if code, w := allowAs(t, a, client, v); code != "" || w.Code != http.StatusUnauthorized {
		t.Fatalf("signed out everywhere during Allow: %d %s, want the session ended", w.Code, w.Body)
	}
	db.onMark = nil
	live.Store(true)

	db.mu.Lock()
	db.down = true
	db.mu.Unlock()
	if code, w := allowAs(t, a, client, v); code != "" || w.Code != http.StatusServiceUnavailable || strings.TrimSpace(w.Body.String()) != msgCantCheck || w.Header().Get("Retry-After") != "60" {
		t.Fatalf("mark unreadable: %d %v %s, want 503 try again with Retry-After, as every outage", w.Code, w.Header(), w.Body)
	}
	db.mu.Lock()
	db.down = false
	db.mu.Unlock()

	type noMarks struct{ Backend }
	a.UseDatabase(func() Backend { return noMarks{db} }, plainSealer{})
	if code, w := allowAs(t, a, client, v); code != "" || w.Code != http.StatusServiceUnavailable {
		t.Fatalf("a database without marks: %d %s, want refused", w.Code, w.Body)
	}
}

// #2123, #2133: Allow refused for a session that still reads pages but
// isn't confirmed (not saved to the database) sends the person straight to
// sign in again, coming back to the consent page: "Start connecting again"
// would show the same page and be refused again. A database that doesn't
// answer says to try again in a minute (signing in again would fail too).
// A session that has ended keeps its message.
func TestAllowRefusedSaysWhatToDo(t *testing.T) {
	t.Parallel()
	s := New("https://m.example", []byte("0123456789abcdef0123456789abcdef"))
	var why atomic.Int64
	var checks atomic.Int64
	s.Check = func(r *http.Request) (*User, Refusal) {
		if r.Method != http.MethodPost {
			t.Errorf("Check asked about a %s", r.Method)
		}
		checks.Add(1)
		return nil, Refusal(why.Load())
	}
	s.LoginURL = func(next string) string { return "/login?next=" + url.QueryEscape(next) }
	s.SignInURL = func(next string) string { return "/login/github?next=" + url.QueryEscape(next) }
	client, err := s.seal(sealed{Kind: "client", ID: randomID(), URIs: []string{"https://app.example/cb"}})
	if err != nil {
		t.Fatal(err)
	}
	v := strings.Repeat("v", 43)

	why.Store(int64(RefusalSignInAgain))
	checkSignInAgain(t, s, client, v, `href="/login/github?next=`)
	// Without a straight sign-in, the Sign in page.
	s.SignInURL = nil
	checkSignInAgain(t, s, client, v, `href="/login?next=`)

	why.Store(int64(RefusalOutage))
	checks.Store(0)
	if code, w := allowAs(t, s, client, v); code != "" || w.Code != http.StatusServiceUnavailable || strings.TrimSpace(w.Body.String()) != msgCantCheck || w.Header().Get("Retry-After") != "60" {
		t.Fatalf("database down: %d %v %s, want 503 %q with Retry-After", w.Code, w.Header(), w.Body, msgCantCheck)
	}
	if n := checks.Load(); n != 1 {
		t.Fatalf("the session was checked %d times, want once: one check gives the person and the reason", n)
	}

	why.Store(int64(RefusalEnded))
	if code, w := allowAs(t, s, client, v); code != "" || w.Code != http.StatusUnauthorized || strings.TrimSpace(w.Body.String()) != msgSessionEnded {
		t.Fatalf("ended session: %d %s", w.Code, w.Body)
	}
	// A reason the server doesn't know counts as ended (fail closed).
	why.Store(99)
	if code, w := allowAs(t, s, client, v); code != "" || w.Code != http.StatusUnauthorized || strings.TrimSpace(w.Body.String()) != msgSessionEnded {
		t.Fatalf("unknown reason: %d %s", w.Code, w.Body)
	}
}

// checkSignInAgain checks Allow answers with the Sign in again page, its
// link starting with prefix and coming back to the same consent page.
func checkSignInAgain(t *testing.T, s *Server, client, v, prefix string) {
	t.Helper()
	code, w := allowAs(t, s, client, v)
	body := w.Body.String()
	if code != "" || w.Code != http.StatusUnauthorized || !strings.Contains(body, ">Sign in again</a>") || strings.Contains(body, "Start connecting again") {
		t.Fatalf("unconfirmed session: %d %s", w.Code, body)
	}
	i := strings.Index(body, prefix)
	if i < 0 {
		t.Fatalf("no sign-in link starting %s: %s", prefix, body)
	}
	link := html.UnescapeString(body[i+len(`href="`):])
	link = link[:strings.Index(link, `"`)]
	u, _ := url.Parse(link)
	back, _ := url.Parse(u.Query().Get("next"))
	if back.Path != "/oauth/authorize" || back.Query().Get("client_id") != client || back.Query().Get("redirect_uri") != "https://app.example/cb" ||
		back.Query().Get("decision") != "" {
		t.Fatalf("comes back to %q, want the consent page for the same app", u.Query().Get("next"))
	}
}

// #2133: the session is checked again after the sign-out mark is read;
// refused then, Allow says what to do next as at the first check.
func TestAllowRefusedAfterTheMark(t *testing.T) {
	t.Parallel()
	db := newMemBackend()
	var live atomic.Bool
	live.Store(true)
	a, _ := skewedCopies(db, time.Now(), &live)
	check := a.Check
	a.Check = func(r *http.Request) (*User, Refusal) {
		u, _ := check(r)
		return u, RefusalSignInAgain
	}
	a.LoginURL = func(next string) string { return "/login?next=" + url.QueryEscape(next) }
	client, _ := a.seal(sealed{Kind: "client", ID: randomID(), URIs: []string{"https://app.example/cb"}})
	v := strings.Repeat("v", 43)
	marks := 0
	db.onMark = func() {
		marks++
		live.Store(false) // the session can't be confirmed from here on
	}
	checkSignInAgain(t, a, client, v, `href="/login?next=`)
	if marks != 1 {
		t.Fatalf("the sign-out mark was read %d times, want once: refused at the second check", marks)
	}
}

// #2133: Deny needs no session: pressing it with a session that can't
// allow apps sends the app access_denied, never to sign in first.
func TestDenyNeedsNoSession(t *testing.T) {
	t.Parallel()
	s := New("https://m.example", []byte("0123456789abcdef0123456789abcdef"))
	s.Check = func(*http.Request) (*User, Refusal) { return nil, RefusalSignInAgain }
	s.LoginURL = func(next string) string { return "/login?next=" + url.QueryEscape(next) }
	client, _ := s.seal(sealed{Kind: "client", ID: randomID(), URIs: []string{"https://app.example/cb"}})
	_, w := decideAs(t, s, client, strings.Repeat("v", 43), "deny")
	loc, _ := url.Parse(w.Header().Get("Location"))
	if w.Code != http.StatusFound || loc == nil || loc.Host != "app.example" || loc.Query().Get("error") != "access_denied" || loc.Query().Get("code") != "" {
		t.Fatalf("Deny: %d %s %s, want the app told access_denied", w.Code, w.Header().Get("Location"), w.Body)
	}
}

// #2161, #2170: without Check (or LoginURL) the consent page would fail on
// the first sign-in, so Routes returns an error (the server stops) and adds
// no endpoints.
func TestRoutesNeedsCheck(t *testing.T) {
	t.Parallel()
	login := func(next string) string { return "/login?next=" + url.QueryEscape(next) }
	check := func(*http.Request) (*User, Refusal) { return nil, RefusalEnded }
	key := []byte("0123456789abcdef0123456789abcdef")
	for _, c := range []struct {
		name  string
		check func(*http.Request) (*User, Refusal)
		login func(string) string
	}{{"no Check", nil, login}, {"no LoginURL", check, nil}, {"neither", nil, nil}} {
		s := New("https://m.example", key)
		s.Check, s.LoginURL = c.check, c.login
		mux := http.NewServeMux()
		if err := s.Routes(mux); !errors.Is(err, ErrNoSignInCheck) {
			t.Fatalf("Routes with %s: %v, want ErrNoSignInCheck", c.name, err)
		}
		// Plain words for whoever runs the server, with what to do (#2223).
		if msg := ErrNoSignInCheck.Error(); strings.Contains(msg, "ForConnector") || strings.Contains(msg, "LoginURL") || !strings.Contains(msg, "report it") {
			t.Fatalf("start-up message names internals or no next step: %q", msg)
		}
		if _, p := mux.Handler(httptest.NewRequest("GET", "/oauth/authorize", nil)); p != "" {
			t.Fatalf("Routes with %s added %q, want no endpoints", c.name, p)
		}
	}
	s := New("https://m.example", key)
	s.Check, s.LoginURL = check, login
	mux := http.NewServeMux()
	if err := s.Routes(mux); err != nil {
		t.Fatalf("Routes with both set: %v", err)
	}
	if _, p := mux.Handler(httptest.NewRequest("GET", "/oauth/authorize", nil)); p == "" {
		t.Fatal("Routes with both set added no consent page")
	}
}

// accountMarks is a database with sign-out marks by account, recording
// which marks were read.
type accountMarks struct {
	*memBackend
	read []int64
}

func (a *accountMarks) AccountSignOutMark(_ context.Context, account int64) (string, error) {
	a.read = append(a.read, account)
	return "account-mark", nil
}

func (a *accountMarks) SpendCode(ctx context.Context, id string, exp time.Time, gid string, g Grant, now time.Time, perUser, grants int) error {
	if g.SignOut == "account-mark" {
		g.SignOut = a.markOf(g.User) // as the database compares it for g.Account
	}
	return a.memBackend.SpendCode(ctx, id, exp, gid, g, now, perUser, grants)
}

// #2102: Allow with the person's account known reads the account's
// sign-out mark by its ID; the code carries the account and the browser
// session to the grant, and the tokens never carry the session.
func TestAllowCarriesTheAccountAndSession(t *testing.T) {
	t.Parallel()
	db := &accountMarks{memBackend: newMemBackend()}
	s := New("https://m.example", []byte("0123456789abcdef0123456789abcdef"))
	s.Check = func(*http.Request) (*User, Refusal) {
		return &User{Login: "octo", ID: 1, AccountID: 42, Session: "browser-hash"}, RefusalEnded
	}
	s.UseDatabase(func() Backend { return db }, plainSealer{})
	client, _ := s.seal(sealed{Kind: "client", ID: randomID(), URIs: []string{"https://app.example/cb"}})
	v := strings.Repeat("v", 43)
	code, w := allowAs(t, s, client, v)
	if code == "" {
		t.Fatalf("Allow: %d %s", w.Code, w.Body)
	}
	if len(db.read) != 1 || db.read[0] != 42 {
		t.Fatalf("marks read for accounts %v, want 42", db.read)
	}
	f := codeFlow{s: s, client: client, code: code, verifier: v}
	out := f.exchange()
	if out.Code != http.StatusOK {
		t.Fatalf("exchange: %d %s", out.Code, out.Body)
	}
	db.mu.Lock()
	var g Grant
	for _, x := range db.grants {
		g = x
	}
	db.mu.Unlock()
	if g.Account != 42 || g.Session != "browser-hash" {
		t.Fatalf("grant %+v, want account 42 and the browser session", g)
	}
	var tok struct {
		Access string `json:"access_token"`
	}
	if err := json.Unmarshal(out.Body.Bytes(), &tok); err != nil {
		t.Fatal(err)
	}
	v2, err := s.open("access", tok.Access)
	if err != nil || v2.User == nil || v2.User.Session != "" || v2.User.AccountID != 42 {
		t.Fatalf("access token user %+v (%v), want account 42 and no session", v2.User, err)
	}
}
