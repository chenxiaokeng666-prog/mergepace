package auth

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A Sessions built without New has no randN: naming an organization
// doesn't panic, and the retry still gets jitter from math/rand.
// This only checks there is no panic: zero jitter would pass too.
func TestNameOrgWithoutNew(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "bad gateway", http.StatusBadGateway)
	}))
	defer gh.Close()
	built, _ := ssoSessions(t, gh)
	now := time.Now()
	cfg := built.cfg
	cfg.Now = func() time.Time { return now }
	s := &Sessions{cfg: cfg}
	sess := &session{user: User{ID: 1}, token: "t", expires: now.Add(time.Hour)}
	if got := s.leftOutOrgs(context.Background(), sess, sess.token, []int64{1}); fmt.Sprint(got) != fmt.Sprint([]LeftOut{{}}) {
		t.Fatalf("leftOutOrgs = %+v, want one unnamed entry", got)
	}
	until := sess.orgNames[1].until
	if until.Before(now.Add(orgRetryTTL)) || !until.Before(now.Add(orgRetryTTL+orgRetryJitter)) {
		t.Fatalf("asked about again at %v, want within [%v, %v)", until, now.Add(orgRetryTTL), now.Add(orgRetryTTL+orgRetryJitter))
	}
}

func TestLeftOutWontNameRemembered(t *testing.T) {
	answers := map[string]func(w http.ResponseWriter){
		"404":           func(w http.ResponseWriter) { http.Error(w, "not found", http.StatusNotFound) },
		"403":           func(w http.ResponseWriter) { http.Error(w, "forbidden", http.StatusForbidden) },
		"invalid login": func(w http.ResponseWriter) { w.Write([]byte(`{"login":"bad/login"}`)) },
	}
	for name, answer := range answers {
		t.Run(name, func(t *testing.T) {
			s, sess, calls := orgServer(t, &answer)
			now := time.Now()
			s.cfg.Now = func() time.Time { return now }
			ctx := context.Background()
			for range 2 {
				if got := s.leftOutOrgs(ctx, sess, sess.token, []int64{1}); fmt.Sprint(got) != fmt.Sprint([]LeftOut{{}}) {
					t.Fatalf("leftOutOrgs = %+v, want one unnamed entry", got)
				}
			}
			if n := calls.Load(); n != 1 {
				t.Fatalf("lookups = %d, want 1 (the answer remembered)", n)
			}
			if n := sess.orgNames[1]; n.login != "" || !n.until.Equal(now.Add(orgUnknownTTL)) {
				t.Fatalf("remembered %+v, want unnamed until %v", n, now.Add(orgUnknownTTL))
			}
		})
	}
}

func TestOrgNamesFullDropsExpiredFirst(t *testing.T) {
	now := time.Now()
	sess := &session{orgNames: map[int64]orgName{}}
	for id := int64(0); id < maxOrgNames; id++ {
		until := now.Add(time.Minute)
		if id%2 == 0 {
			until = now // expired
		}
		sess.orgNames[id+100] = orgName{login: "o", until: until}
	}
	pruneOrgNames(sess, now)
	if len(sess.orgNames) != maxOrgNames/2 {
		t.Fatalf("after pruning: %d names, want %d (only the expired ones dropped)", len(sess.orgNames), maxOrgNames/2)
	}
	for id := range sess.orgNames {
		if id%2 == 0 {
			t.Fatalf("expired name %d kept", id)
		}
	}
	// Nothing expired and still full: only the one asked about again
	// soonest is dropped.
	for id := int64(0); len(sess.orgNames) < maxOrgNames; id++ {
		sess.orgNames[id+1000] = orgName{until: now.Add(time.Hour)}
	}
	sess.orgNames[1001] = orgName{until: now.Add(time.Second)}
	pruneOrgNames(sess, now)
	if len(sess.orgNames) != maxOrgNames-1 {
		t.Fatalf("a full map with nothing expired kept %d names, want %d", len(sess.orgNames), maxOrgNames-1)
	}
	if _, ok := sess.orgNames[1001]; ok {
		t.Fatal("the name asked about again soonest was kept")
	}
}

// ForgetRepos hands back the last full list, and says when there is none
// (never listed, or over maxAccess); it drops this session's list and
// "can't see it" answers only, keeping "can see it" ones.
func TestForgetRepos(t *testing.T) {
	var n atomic.Int32 // repositories listed
	n.Store(2)
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/user/installations":
			w.Write([]byte(`{"installations":[{"id":7}]}`))
		case "/user/installations/7/repositories":
			page := 1
			fmt.Sscan(r.URL.Query().Get("page"), &page)
			var names []string
			for i := (page - 1) * 100; i < page*100 && i < int(n.Load()); i++ {
				names = append(names, fmt.Sprintf(`{"full_name":"Acme/r%03d"}`, i))
			}
			fmt.Fprintf(w, `{"repositories":[%s]}`, strings.Join(names, ","))
		}
	}))
	defer gh.Close()
	s, _ := New(Config{ClientID: "c", ClientSecret: "s", PublicURL: "http://localhost:8080", APIURL: gh.URL, HTTP: gh.Client()})
	now := time.Now()
	for _, id := range []string{idA, idB} {
		sess := &session{user: User{ID: 1}, token: "t", expires: now.Add(time.Hour)}
		sess.accessCache().Put("acme/gone", seen{ok: false, at: now})
		sess.accessCache().Put("acme/public", seen{ok: true, at: now})
		s.sessions[id] = sess
	}
	req := func(id string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.AddCookie(&http.Cookie{Name: "mp_session", Value: id})
		return r
	}
	ctx := context.Background()

	if known, full := s.ForgetRepos(req(idA)); full || len(known) != 0 {
		t.Fatalf("never listed: %v %v, want none and not full", known, full)
	}
	s.Repos(ctx, req(idA))
	s.Repos(ctx, req(idB))
	known, full := s.ForgetRepos(req(idA))
	if !full || strings.Join(known, ",") != "acme/r000,acme/r001" {
		t.Fatalf("listed: %v %v", known, full)
	}
	a, b := s.sessions[idA], s.sessions[idB]
	if _, ok := a.accessAnswer("acme/gone"); ok {
		t.Fatal("session a kept its \"can't see\" answer")
	}
	if pub, _ := a.accessAnswer("acme/public"); !pub.ok {
		t.Fatal("session a lost its \"can see\" answer")
	}
	if _, ok := b.accessAnswer("acme/gone"); !ok || !b.listedOK {
		t.Fatal("another session's list or answers were forgotten")
	}
	if _, full := s.ForgetRepos(req(idA)); full {
		t.Fatal("a list handed back once counts again")
	}
	// A repository installed since: session a reads its list again and
	// sees it; session b keeps its own list until it forgets it too.
	n.Store(3)
	if got, _ := s.Repos(ctx, req(idA)); len(got) != 3 {
		t.Fatalf("session a after forgetting: %v, want the new repository too", got)
	}
	if got, _ := s.Repos(ctx, req(idB)); len(got) != 2 {
		t.Fatalf("session b: %v, want its own list kept", got)
	}
	s.ForgetRepos(req(idB))
	if got, _ := s.Repos(ctx, req(idB)); len(got) != 3 {
		t.Fatalf("session b after forgetting: %v", got)
	}
	s.ForgetRepos(req(idA))

	n.Store(maxAccess + 1)
	s.Repos(ctx, req(idA))
	if known, full := s.ForgetRepos(req(idA)); full || len(known) != 0 {
		t.Fatalf("over maxAccess: %d known, full %v; want none", len(known), full)
	}
	if _, full := s.ForgetRepos(httptest.NewRequest(http.MethodGet, "/", nil)); full {
		t.Fatal("no session: full")
	}
}

// A session removed here while the database read fails (dropped for the
// cap, or ended by another request without a sign-out record) isn't
// answered from the copy read before: fail closed (#1328).
func TestRemovedDuringFailedReadStaysOut(t *testing.T) {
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
	s.mu.Lock()
	clear(s.sessions)
	s.mu.Unlock()
	close(db.release) // the read fails: no answer from the database
	if u := <-got; u != nil {
		t.Fatal("a failed read answered signed in for a session removed meanwhile")
	}
}

// #343: CanWrite answers from the permissions the repository list already
// carries (push or admin), with no call of its own, only for accessTTL
// after the list was read, and false for anything it doesn't know.
func TestCanWriteFromTheRepositoryList(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.URL.Path {
		case "/user/installations":
			w.Write([]byte(`{"installations":[{"id":7}]}`))
		case "/user/installations/7/repositories":
			w.Write([]byte(`{"repositories":[
				{"full_name":"Acme/Push","permissions":{"push":true,"pull":true}},
				{"full_name":"acme/admin","permissions":{"admin":true,"push":false}},
				{"full_name":"acme/read","permissions":{"pull":true,"triage":true}},
				{"full_name":"acme/none"}]}`))
		}
	}))
	defer gh.Close()
	var mu sync.Mutex
	now := time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	s, _ := New(Config{ClientID: "c", ClientSecret: "s", PublicURL: "http://localhost:8080", APIURL: gh.URL, HTTP: gh.Client(), Now: clock})
	s.sessions[testSID] = &session{user: User{ID: 1}, token: "t", expires: now.Add(time.Hour)}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: "mp_session", Value: testSID})

	if s.CanWrite(r, "acme/push") {
		t.Fatal("write access before any list was read")
	}
	if _, err := s.Repos(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	listed := calls.Load()
	for repo, want := range map[string]bool{"acme/push": true, "ACME/Admin": true, "acme/read": false, "acme/none": false, "acme/other": false} {
		if got := s.CanWrite(r, repo); got != want {
			t.Errorf("CanWrite(%q) = %v, want %v", repo, got, want)
		}
	}
	if calls.Load() != listed {
		t.Errorf("CanWrite made %d calls to GitHub", calls.Load()-listed)
	}
	// Someone else, or nobody signed in, gets nothing.
	other := httptest.NewRequest(http.MethodGet, "/", nil)
	other.AddCookie(&http.Cookie{Name: "mp_session", Value: idA})
	if s.CanWrite(other, "acme/push") || s.CanWrite(httptest.NewRequest(http.MethodGet, "/", nil), "acme/push") {
		t.Error("write access without the session that read the list")
	}
	// Past the list's lifetime, nothing is known until it is read again.
	mu.Lock()
	now = now.Add(accessTTL)
	mu.Unlock()
	if s.CanWrite(r, "acme/push") {
		t.Error("write access kept past the list's lifetime")
	}
	if _, err := s.Repos(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if !s.CanWrite(r, "acme/push") {
		t.Error("write access not kept from the list read again")
	}
}

// CanWrite keeps at most maxWritable repositories, the list's first.
func TestCanWriteIsBounded(t *testing.T) {
	t.Parallel()
	const n = maxWritable + 50
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/user/installations":
			w.Write([]byte(`{"installations":[{"id":7}]}`))
		case "/user/installations/7/repositories":
			page := 1
			fmt.Sscan(r.URL.Query().Get("page"), &page)
			var names []string
			for i := (page - 1) * 100; i < page*100 && i < n; i++ {
				names = append(names, fmt.Sprintf(`{"full_name":"acme/r%04d","permissions":{"push":true}}`, i))
			}
			fmt.Fprintf(w, `{"repositories":[%s]}`, strings.Join(names, ","))
		}
	}))
	defer gh.Close()
	s, _ := New(Config{ClientID: "c", ClientSecret: "s", PublicURL: "http://localhost:8080", APIURL: gh.URL, HTTP: gh.Client()})
	s.sessions[testSID] = &session{user: User{ID: 1}, token: "t", expires: time.Now().Add(time.Hour)}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: "mp_session", Value: testSID})
	if _, err := s.Repos(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if got := len(s.sessions[testSID].writable); got != maxWritable {
		t.Fatalf("%d kept, want %d", got, maxWritable)
	}
	if !s.CanWrite(r, "acme/r0000") || !s.CanWrite(r, fmt.Sprintf("acme/r%04d", maxWritable-1)) || s.CanWrite(r, fmt.Sprintf("acme/r%04d", maxWritable)) {
		t.Error("not the list's first maxWritable kept")
	}
}

// #2842: the repository list keeps which repositories are private, so a
// private repository's usage shows to anyone who can see it. Unknown is
// false: no list, a stale one, a public repository or one not listed.
func TestCanSeePrivateFromTheRepositoryList(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.URL.Path {
		case "/user/installations":
			w.Write([]byte(`{"installations":[{"id":7}]}`))
		case "/user/installations/7/repositories":
			w.Write([]byte(`{"repositories":[
				{"full_name":"Acme/Secret","private":true,"permissions":{"pull":true}},
				{"full_name":"acme/mine","private":true,"permissions":{"push":true}},
				{"full_name":"acme/open","private":false,"permissions":{"pull":true}},
				{"full_name":"acme/unsaid"}]}`))
		}
	}))
	defer gh.Close()
	var mu sync.Mutex
	now := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	s, _ := New(Config{ClientID: "c", ClientSecret: "s", PublicURL: "http://localhost:8080", APIURL: gh.URL, HTTP: gh.Client(), Now: clock})
	s.sessions[testSID] = &session{user: User{ID: 1}, token: "t", expires: now.Add(time.Hour)}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: "mp_session", Value: testSID})

	if s.CanSeePrivate(r, "acme/secret") {
		t.Fatal("private before any list was read")
	}
	if _, err := s.Repos(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	listed := calls.Load()
	for repo, want := range map[string]bool{"acme/secret": true, "ACME/Mine": true, "acme/open": false, "acme/unsaid": false, "acme/other": false} {
		if got := s.CanSeePrivate(r, repo); got != want {
			t.Errorf("CanSeePrivate(%q) = %v, want %v", repo, got, want)
		}
	}
	if calls.Load() != listed {
		t.Errorf("CanSeePrivate made %d calls to GitHub", calls.Load()-listed)
	}
	other := httptest.NewRequest(http.MethodGet, "/", nil)
	other.AddCookie(&http.Cookie{Name: "mp_session", Value: idA})
	if s.CanSeePrivate(other, "acme/secret") || s.CanSeePrivate(httptest.NewRequest(http.MethodGet, "/", nil), "acme/secret") {
		t.Error("private without the session that read the list")
	}
	mu.Lock()
	now = now.Add(accessTTL)
	mu.Unlock()
	if s.CanSeePrivate(r, "acme/secret") {
		t.Error("kept past the list's lifetime")
	}
	if _, err := s.Repos(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if !s.CanSeePrivate(r, "acme/secret") {
		t.Error("not kept from the list read again")
	}
}

// CanSeePrivate keeps at most maxPrivate repositories, the list's first.
func TestCanSeePrivateIsBounded(t *testing.T) {
	t.Parallel()
	const n = maxPrivate + 50
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/user/installations":
			w.Write([]byte(`{"installations":[{"id":7}]}`))
		case "/user/installations/7/repositories":
			page := 1
			fmt.Sscan(r.URL.Query().Get("page"), &page)
			var names []string
			for i := (page - 1) * 100; i < page*100 && i < n; i++ {
				names = append(names, fmt.Sprintf(`{"full_name":"acme/r%04d","private":true}`, i))
			}
			fmt.Fprintf(w, `{"repositories":[%s]}`, strings.Join(names, ","))
		}
	}))
	defer gh.Close()
	s, _ := New(Config{ClientID: "c", ClientSecret: "s", PublicURL: "http://localhost:8080", APIURL: gh.URL, HTTP: gh.Client()})
	s.sessions[testSID] = &session{user: User{ID: 1}, token: "t", expires: time.Now().Add(time.Hour)}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: "mp_session", Value: testSID})
	if _, err := s.Repos(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if got := len(s.sessions[testSID].private); got != maxPrivate {
		t.Fatalf("%d kept, want %d", got, maxPrivate)
	}
	if !s.CanSeePrivate(r, "acme/r0000") || !s.CanSeePrivate(r, fmt.Sprintf("acme/r%04d", maxPrivate-1)) || s.CanSeePrivate(r, fmt.Sprintf("acme/r%04d", maxPrivate)) {
		t.Error("not the list's first maxPrivate kept")
	}
}

// #3943: the person's own token is handed out for reading a repository
// only while a recent check found they can open it; a refusal, an old
// check, no check or no session gives none (fail closed), and handing it
// out never changes an access answer.
func TestReadTokenOnlyForRepositoriesSeen(t *testing.T) {
	t.Parallel()

	var calls atomic.Int32
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/repos/acme/app" {
			w.Write([]byte(`{}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer gh.Close()
	s, r := ssoSessions(t, gh)
	now := time.Now()
	s.cfg.Now = func() time.Time { return now }
	s.sessions[testSID].user.Login = "octo"

	if _, _, ok := s.ReadToken(r, "acme/app"); ok {
		t.Fatal("a token before any check of the repository")
	}
	for _, repo := range []string{"acme/app", "acme/hidden"} {
		if _, err := s.CanSee(context.Background(), r, repo); err != nil {
			t.Fatal(err)
		}
	}
	login, tok, ok := s.ReadToken(r, "Acme/App")
	if !ok || login != "octo" || tok != "t" {
		t.Fatalf("ReadToken = %q %q %v, want octo's token", login, tok, ok)
	}
	if _, _, ok := s.ReadToken(r, "acme/hidden"); ok {
		t.Fatal("a token for a repository the person can't open")
	}
	if _, _, ok := s.ReadToken(r, "acme/other"); ok {
		t.Fatal("a token for a repository never checked")
	}
	before := calls.Load()
	for i := 0; i < 2; i++ {
		s.ReadToken(r, "acme/app")
		if ok, _ := s.CanSee(context.Background(), r, "acme/app"); !ok {
			t.Fatal("access changed after handing out the token")
		}
		if ok, _ := s.CanSee(context.Background(), r, "acme/hidden"); ok {
			t.Fatal("access widened after handing out the token")
		}
	}
	if calls.Load() != before {
		t.Fatalf("ReadToken asked GitHub: %d calls", calls.Load()-before)
	}
	// The check is old: no token until the next one.
	now = now.Add(accessTTL)
	if _, _, ok := s.ReadToken(r, "acme/app"); ok {
		t.Fatal("a token from a check accessTTL old")
	}
	// No session: none.
	if _, _, ok := s.ReadToken(httptest.NewRequest(http.MethodGet, "/", nil), "acme/app"); ok {
		t.Fatal("a token without a session")
	}
}
