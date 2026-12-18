package auth

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRateLimitIsNotRememberedAsNoAccess(t *testing.T) {
	var calls atomic.Int32
	limited := atomic.Bool{}
	limited.Store(true)
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if limited.Load() {
			w.Header().Set("X-RateLimit-Remaining", "0")
			http.Error(w, "rate limited", http.StatusForbidden)
			return
		}
		w.Write([]byte(`{}`))
	}))
	defer gh.Close()
	s, _ := New(Config{ClientID: "c", ClientSecret: "s", PublicURL: "http://localhost:8080", APIURL: gh.URL, HTTP: gh.Client()})
	s.sessions[testSID] = &session{user: User{ID: 1}, token: "t", expires: time.Now().Add(time.Hour)}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: "mp_session", Value: testSID})
	if _, err := s.CanSee(context.Background(), r, "acme/app"); err == nil {
		t.Fatal("a rate-limited answer gave no error")
	}
	limited.Store(false)
	if ok, err := s.CanSee(context.Background(), r, "acme/app"); !ok || err != nil {
		t.Fatalf("after the limit: %v %v, want access (nothing cached)", ok, err)
	}
}

func TestReposListsThousands(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/user/installations":
			w.Write([]byte(`{"installations":[{"id":7}]}`))
		case r.URL.Path == "/user/installations/7/repositories":
			page := 1
			fmt.Sscan(r.URL.Query().Get("page"), &page)
			var names []string
			for i := (page - 1) * 100; i < page*100 && i < 2000; i++ {
				names = append(names, fmt.Sprintf(`{"full_name":"acme/r%04d"}`, i))
			}
			fmt.Fprintf(w, `{"repositories":[%s]}`, strings.Join(names, ","))
		}
	}))
	defer gh.Close()
	s, _ := New(Config{ClientID: "c", ClientSecret: "s", PublicURL: "http://localhost:8080", APIURL: gh.URL, HTTP: gh.Client()})
	s.sessions[testSID] = &session{user: User{ID: 1}, token: "t", expires: time.Now().Add(time.Hour)}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: "mp_session", Value: testSID})
	repos, err := s.Repos(context.Background(), r)
	if err != nil || len(repos) != 2000 {
		t.Fatalf("got %d repositories (%v), want 2000", len(repos), err)
	}
}

func TestSSORequiredIsExplainedNotRemembered(t *testing.T) {
	const link = "https://github.example/orgs/acme/sso?authorization_request=abc123"
	for _, tc := range []struct {
		name, header, want string
	}{
		{"link on the GitHub host", "required; url=" + link, link},
		{"link on another host", "required; url=https://evil.example/orgs/acme/sso", ""},
		{"link not https", "required; url=http://github.example/orgs/acme/sso", ""},
		{"link with a user", "required; url=https://me@github.example/orgs/acme/sso", ""},
		{"link not absolute", "required; url=//evil.example/x", ""},
		{"no link", "required", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			var authorized atomic.Bool
			gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if !authorized.Load() {
					w.Header().Set("X-GitHub-SSO", tc.header)
					http.Error(w, `{"message":"Resource protected by organization SAML enforcement."}`, http.StatusForbidden)
					return
				}
				w.Write([]byte(`{}`))
			}))
			defer gh.Close()
			s, r := ssoSessions(t, gh)
			if ok, err := s.CanSee(context.Background(), r, "acme/app"); ok || err != nil {
				t.Fatalf("CanSee = %v %v, want refused without an error", ok, err)
			}
			need, got := s.NeedsSSO(r, "Acme/App")
			if !need || got != tc.want {
				t.Fatalf("NeedsSSO = %v %q, want true %q", need, got, tc.want)
			}
			if need, _ := s.NeedsSSO(r, "acme/other"); need {
				t.Fatal("another repository needs single sign-on too")
			}
			// Not remembered as "can't see": after authorizing, a reload works.
			authorized.Store(true)
			if ok, err := s.CanSee(context.Background(), r, "acme/app"); !ok || err != nil {
				t.Fatalf("after authorizing: %v %v, want access", ok, err)
			}
			if calls.Load() != 2 {
				t.Fatalf("%d calls to GitHub, want 2 (the refusal isn't cached)", calls.Load())
			}
			if need, _ := s.NeedsSSO(r, "acme/app"); need {
				t.Fatal("still needs single sign-on after access")
			}
		})
	}
}

func TestPlain403And404AreUnchanged(t *testing.T) {
	var calls atomic.Int32
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/repos/acme/forbidden" {
			http.Error(w, "no", http.StatusForbidden)
			return
		}
		http.NotFound(w, r)
	}))
	defer gh.Close()
	s, r := ssoSessions(t, gh)
	for _, repo := range []string{"acme/forbidden", "acme/missing"} {
		for i := 0; i < 2; i++ {
			if ok, err := s.CanSee(context.Background(), r, repo); ok || err != nil {
				t.Fatalf("%s: %v %v, want refused", repo, ok, err)
			}
		}
		if need, _ := s.NeedsSSO(r, repo); need {
			t.Fatalf("%s: plain refusal reads as single sign-on", repo)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("%d calls to GitHub, want 2 (plain refusals are remembered)", calls.Load())
	}
}

func TestReposNotesOrganizationsLeftOut(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/user/installations":
			w.Write([]byte(`{"installations":[{"id":7}]}`))
		case "/user/installations/7/repositories":
			w.Header().Set("X-GitHub-SSO", "partial-results; organizations=21955855,20582480,21955855")
			w.Write([]byte(`{"repositories":[{"full_name":"acme/app"}]}`))
		case "/organizations/21955855":
			w.Write([]byte(`{"login":"bigcorp"}`))
		case "/organizations/20582480":
			w.Write([]byte(`{"login":"bad/login"}`)) // not a login: no link
		default:
			http.NotFound(w, r)
		}
	}))
	defer gh.Close()
	s, r := ssoSessions(t, gh)
	repos, err := s.Repos(context.Background(), r)
	if err != nil || len(repos) != 1 {
		t.Fatalf("Repos = %v %v", repos, err)
	}
	got := s.LeftOut(r)
	want := []LeftOut{{Org: "bigcorp", URL: "https://github.example/orgs/bigcorp/sso"}, {}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("LeftOut = %+v, want %+v", got, want)
	}
}

func TestReposWithoutSSOLeavesNothingOut(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/user/installations":
			w.Write([]byte(`{"installations":[{"id":7}]}`))
		default:
			w.Write([]byte(`{"repositories":[{"full_name":"acme/app"}]}`))
		}
	}))
	defer gh.Close()
	s, r := ssoSessions(t, gh)
	if _, err := s.Repos(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if got := s.LeftOut(r); len(got) != 0 {
		t.Fatalf("LeftOut = %+v, want none", got)
	}
}

func TestSSOClearedWhenListed(t *testing.T) {
	var authorized atomic.Bool
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !authorized.Load() {
			w.Header().Set("X-GitHub-SSO", "required; url=https://github.example/orgs/acme/sso")
			http.Error(w, "SAML", http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/user/installations":
			w.Write([]byte(`{"installations":[{"id":7}]}`))
		case "/user/installations/7/repositories":
			w.Write([]byte(`{"repositories":[{"full_name":"Acme/App"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer gh.Close()
	s, r := ssoSessions(t, gh)
	if ok, _ := s.CanSee(context.Background(), r, "acme/app"); ok {
		t.Fatal("CanSee before authorizing: want refused")
	}
	if need, _ := s.NeedsSSO(r, "acme/app"); !need {
		t.Fatal("want single sign-on needed before authorizing")
	}
	// The person authorizes, then opens All repositories first.
	authorized.Store(true)
	if repos, err := s.Repos(context.Background(), r); err != nil || len(repos) != 1 {
		t.Fatalf("Repos = %v %v", repos, err)
	}
	if need, _ := s.NeedsSSO(r, "acme/app"); need {
		t.Fatal("still needs single sign-on after the list showed the repository")
	}
	if ok, err := s.CanSee(context.Background(), r, "acme/app"); !ok || err != nil {
		t.Fatalf("CanSee = %v %v, want access", ok, err)
	}
}

func TestNeedsSSOIgnoredWhenFreshlySeen(t *testing.T) {
	gh := httptest.NewServer(http.NotFoundHandler())
	defer gh.Close()
	s, r := ssoSessions(t, gh)
	sess := s.sessions[testSID]
	sess.ssoCache().Put("acme/app", ssoSeen{at: time.Now()})
	sess.accessCache().Put("acme/app", seen{ok: true, at: time.Now()})
	if need, _ := s.NeedsSSO(r, "acme/app"); need {
		t.Fatal("a fresh \"can see\" should win over an older single sign-on refusal")
	}
}

func TestSSOHeaderOnlyCountsOn403(t *testing.T) {
	var calls atomic.Int32
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("X-GitHub-SSO", "required; url=https://github.example/orgs/acme/sso")
		http.Error(w, "down", http.StatusInternalServerError)
	}))
	defer gh.Close()
	s, r := ssoSessions(t, gh)
	if ok, err := s.CanSee(context.Background(), r, "acme/app"); ok || err == nil {
		t.Fatalf("CanSee = %v %v, want an error for a 500", ok, err)
	}
	if need, _ := s.NeedsSSO(r, "acme/app"); need {
		t.Fatal("a 500 read as single sign-on")
	}
}

func TestSSOHeaderIgnoredOn401(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-GitHub-SSO", "required; url=https://github.example/orgs/acme/sso")
		http.Error(w, "bad credentials", http.StatusUnauthorized)
	}))
	defer gh.Close()
	s, r := ssoSessions(t, gh)
	if ok, err := s.CanSee(context.Background(), r, "acme/app"); ok || err != nil {
		t.Fatalf("CanSee = %v %v, want refused without an error", ok, err)
	}
	if need, _ := s.NeedsSSO(r, "acme/app"); need {
		t.Fatal("a 401 read as single sign-on")
	}
	if _, ok := s.sessions[testSID].ssoAnswer("acme/app"); ok {
		t.Fatal("sso kept for a 401")
	}
}

func TestLeftOutNamesCachedAndUnnamedCollapsed(t *testing.T) {
	var named atomic.Int32
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/user/installations":
			w.Write([]byte(`{"installations":[{"id":7}]}`))
		case "/user/installations/7/repositories":
			w.Header().Set("X-GitHub-SSO", "partial-results; organizations=1,2,3,4")
			w.Write([]byte(`{"repositories":[{"full_name":"acme/app"}]}`))
		case "/organizations/1":
			named.Add(1)
			w.Write([]byte(`{"login":"bigcorp"}`))
		case "/organizations/3":
			named.Add(1)
			w.Write([]byte(`{"login":"bad/login"}`))
		case "/organizations/2", "/organizations/4": // GitHub won't say
			named.Add(1)
			http.NotFound(w, r)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	}))
	defer gh.Close()
	s, r := ssoSessions(t, gh)
	now := time.Now()
	s.cfg.Now = func() time.Time { return now }
	ctx := context.Background()
	sess := s.sessions[testSID]
	sess.expires = now.Add(sessionTTL)
	want := []LeftOut{{Org: "bigcorp", URL: "https://github.example/orgs/bigcorp/sso"}, {}}
	rebuild := func(step string, lookups int32) {
		t.Helper()
		if _, err := s.listRepos(ctx, sess, sess.token); err != nil {
			t.Fatal(err)
		}
		if got := s.LeftOut(r); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("%s: LeftOut = %+v, want %+v", step, got, want)
		}
		if n := named.Swap(0); n != lookups {
			t.Fatalf("%s: organization lookups = %d, want %d", step, n, lookups)
		}
	}
	// All four are asked once, then remembered: the unnamed ones too.
	rebuild("first", 4)
	rebuild("again", 0)
	// The unnamed ones are asked again after a while (they may get a name).
	now = now.Add(orgUnknownTTL)
	rebuild("unnamed stale", 3)
	// Names expire too, so a renamed organization shows its new name.
	now = now.Add(orgNameTTL)
	rebuild("names stale", 4)
}

func TestLeftOutNoAnswerRetriedLater(t *testing.T) {
	gh := httptest.NewServer(http.NotFoundHandler())
	s, _ := ssoSessions(t, gh)
	gh.Close() // GitHub can't be reached: no answer at all
	now := time.Now()
	s.cfg.Now = func() time.Time { return now }
	sess := s.sessions[testSID]
	if got := s.leftOutOrgs(context.Background(), sess, sess.token, []int64{1}); fmt.Sprint(got) != fmt.Sprint([]LeftOut{{}}) {
		t.Fatalf("leftOutOrgs = %+v, want one unnamed entry", got)
	}
	// Unnamed, and asked about again only after a short while.
	if n, ok := sess.orgNames[1]; !ok || n.login != "" || !n.until.Equal(now.Add(orgRetryTTL)) {
		t.Fatalf("after no answer: remembered %+v (%v), want unnamed until %v", n, ok, now.Add(orgRetryTTL))
	}
}

func TestLeftOutFailuresRetriedLater(t *testing.T) {
	failures := map[string]func(w http.ResponseWriter){
		"5xx": func(w http.ResponseWriter) { http.Error(w, "bad gateway", http.StatusBadGateway) },
		"429": func(w http.ResponseWriter) { http.Error(w, "slow down", http.StatusTooManyRequests) },
		"rate limit 403": func(w http.ResponseWriter) {
			w.Header().Set("X-RateLimit-Remaining", "0")
			http.Error(w, "rate limited", http.StatusForbidden)
		},
		"secondary rate limit 403": func(w http.ResponseWriter) {
			w.Header().Set("Retry-After", "60")
			http.Error(w, "rate limited", http.StatusForbidden)
		},
		"401":      func(w http.ResponseWriter) { http.Error(w, "bad credentials", http.StatusUnauthorized) },
		"bad body": func(w http.ResponseWriter) { w.Write([]byte(`{"login":`)) },
	}
	for name, fail := range failures {
		t.Run(name, func(t *testing.T) {
			answer := fail
			s, sess, calls := orgServer(t, &answer)
			now := time.Now()
			s.cfg.Now = func() time.Time { return now }
			ctx := context.Background()
			// A new organization stays unnamed, and is asked about again
			// only after orgRetryTTL, not on every rebuild.
			for range 2 {
				if got := s.leftOutOrgs(ctx, sess, sess.token, []int64{1}); fmt.Sprint(got) != fmt.Sprint([]LeftOut{{}}) {
					t.Fatalf("leftOutOrgs = %+v, want one unnamed entry", got)
				}
			}
			if n := calls.Swap(0); n != 1 {
				t.Fatalf("lookups while GitHub fails = %d, want 1", n)
			}
			if n := sess.orgNames[1]; n.login != "" || !n.until.Equal(now.Add(orgRetryTTL)) {
				t.Fatalf("after a failed lookup: remembered %+v, want unnamed until %v", n, now.Add(orgRetryTTL))
			}
			// A known name whose refresh fails is kept, and asked about
			// again soon.
			now = now.Add(orgRetryTTL)
			answer = func(w http.ResponseWriter) { w.Write([]byte(`{"login":"bigcorp"}`)) }
			if got := s.leftOutOrgs(ctx, sess, sess.token, []int64{1}); len(got) != 1 || got[0].Org != "bigcorp" {
				t.Fatalf("after the retry: leftOutOrgs = %+v, want bigcorp", got)
			}
			now = now.Add(orgNameTTL)
			answer = fail
			want := []LeftOut{{Org: "bigcorp", URL: "https://github.example/orgs/bigcorp/sso"}}
			if got := s.leftOutOrgs(ctx, sess, sess.token, []int64{1}); fmt.Sprint(got) != fmt.Sprint(want) {
				t.Fatalf("after a failed refresh: leftOutOrgs = %+v, want %+v", got, want)
			}
			if n := sess.orgNames[1]; n.login != "bigcorp" || !n.until.Equal(now.Add(orgRetryTTL)) {
				t.Fatalf("after a failed refresh: remembered %+v, want bigcorp until %v", n, now.Add(orgRetryTTL))
			}
		})
	}
}

// GitHub's secondary rate limit can come as a 403 with neither Retry-After
// nor X-RateLimit-Remaining: 0, so a 403 doesn't hide a name already known.
func TestLeftOutKnownNameKeptOnAny403(t *testing.T) {
	answer := func(w http.ResponseWriter) { w.Write([]byte(`{"login":"bigcorp"}`)) }
	s, sess, _ := orgServer(t, &answer)
	now := time.Now()
	s.cfg.Now = func() time.Time { return now }
	ctx := context.Background()
	s.leftOutOrgs(ctx, sess, sess.token, []int64{1})
	now = now.Add(orgNameTTL)
	answer = func(w http.ResponseWriter) { http.Error(w, "forbidden", http.StatusForbidden) }
	want := []LeftOut{{Org: "bigcorp", URL: "https://github.example/orgs/bigcorp/sso"}}
	if got := s.leftOutOrgs(ctx, sess, sess.token, []int64{1}); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("after a bare 403: leftOutOrgs = %+v, want %+v", got, want)
	}
	if n := sess.orgNames[1]; n.login != "bigcorp" || !n.until.Equal(now.Add(orgRetryTTL)) {
		t.Fatalf("after a bare 403: remembered %+v, want bigcorp until %v", n, now.Add(orgRetryTTL))
	}
}

// A known name refused with a 403 every time is kept, but asked about again
// less often after a few: every orgUnknownTTL instead of every orgRetryTTL.
// Any other answer starts the count again.
func TestLeftOutRepeated403sBackOff(t *testing.T) {
	answer := func(w http.ResponseWriter) { w.Write([]byte(`{"login":"bigcorp"}`)) }
	s, sess, calls := orgServer(t, &answer)
	now := time.Now()
	s.cfg.Now = func() time.Time { return now }
	ctx := context.Background()
	s.leftOutOrgs(ctx, sess, sess.token, []int64{1})
	now = now.Add(orgNameTTL)
	forbid := func(w http.ResponseWriter) { http.Error(w, "forbidden", http.StatusForbidden) }
	answer = forbid
	want := []LeftOut{{Org: "bigcorp", URL: "https://github.example/orgs/bigcorp/sso"}}
	check := func(step string, wait time.Duration, forbidden int) {
		t.Helper()
		if got := s.leftOutOrgs(ctx, sess, sess.token, []int64{1}); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("%s: leftOutOrgs = %+v, want %+v", step, got, want)
		}
		if n := sess.orgNames[1]; n.login != "bigcorp" || !n.until.Equal(now.Add(wait)) || n.forbidden != forbidden {
			t.Fatalf("%s: remembered %+v, want bigcorp until %v after %d 403s", step, n, now.Add(wait), forbidden)
		}
		now = now.Add(wait)
	}
	for i := 1; i < orgMaxForbid; i++ {
		check(fmt.Sprintf("403 number %d", i), orgRetryTTL, i)
	}
	check("403s keep coming", orgUnknownTTL, orgMaxForbid)
	check("and still", orgUnknownTTL, orgMaxForbid+1)
	// Another failure keeps the name and starts the count again.
	answer = func(w http.ResponseWriter) { http.Error(w, "bad gateway", http.StatusBadGateway) }
	check("then a 5xx", orgRetryTTL, 0)
	answer = forbid
	check("a 403 again", orgRetryTTL, 1)
	if n := calls.Load(); n != int32(orgMaxForbid)+4 { // the first lookup, then one per check
		t.Fatalf("lookups = %d, want %d", n, orgMaxForbid+4)
	}
}

// Retries after one outage are spread over orgRetryJitter, so they don't
// all come due on the same rebuild.
func TestLeftOutRetriesSpread(t *testing.T) {
	answer := func(w http.ResponseWriter) { http.Error(w, "bad gateway", http.StatusBadGateway) }
	var calls atomic.Int32
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		answer(w)
	}))
	defer gh.Close()
	s, _ := ssoSessions(t, gh)
	s.randN = rand.New(rand.NewPCG(1, 2)).Int64N
	sess := s.sessions[testSID]
	now := time.Now()
	s.cfg.Now = func() time.Time { return now }
	ids := []int64{1, 2, 3, 4, 5, 6, 7, 8}
	s.leftOutOrgs(context.Background(), sess, sess.token, ids)
	times := map[time.Time]bool{}
	for _, id := range ids {
		until := sess.orgNames[id].until
		if until.Before(now.Add(orgRetryTTL)) || !until.Before(now.Add(orgRetryTTL+orgRetryJitter)) {
			t.Fatalf("organization %d asked about again at %v, want within [%v, %v)", id, until, now.Add(orgRetryTTL), now.Add(orgRetryTTL+orgRetryJitter))
		}
		times[until] = true
	}
	if len(times) < len(ids)/2 {
		t.Fatalf("retry times = %d different for %d organizations, want them spread", len(times), len(ids))
	}
	// One rebuild just after orgRetryTTL asks about only those due by then.
	now = now.Add(orgRetryTTL + orgRetryJitter/2)
	due := 0
	for _, id := range ids {
		if !now.Before(sess.orgNames[id].until) {
			due++
		}
	}
	if due == 0 || due == len(ids) {
		t.Fatalf("due at %v: %d of %d, want some but not all", orgRetryTTL+orgRetryJitter/2, due, len(ids))
	}
	calls.Store(0)
	s.leftOutOrgs(context.Background(), sess, sess.token, ids)
	if n := calls.Load(); n != int32(due) {
		t.Fatalf("lookups = %d, want %d (only those due)", n, due)
	}
}

// Entries that wait orgUnknownTTL are spread over orgRetryJitter too, so
// those from one outage don't all come due together: a 404, a 403 that isn't
// a rate limit, and the orgMaxForbid-th 403 in a row on a known name.
func TestLeftOutUnknownSpread(t *testing.T) {
	cases := []struct {
		name   string
		answer func(w http.ResponseWriter)
		prev   orgName
		login  string
	}{
		{"404", func(w http.ResponseWriter) { http.Error(w, "not found", http.StatusNotFound) }, orgName{}, ""},
		{"403 not a rate limit", func(w http.ResponseWriter) { http.Error(w, "forbidden", http.StatusForbidden) }, orgName{}, ""},
		{"third 403 on a known name", func(w http.ResponseWriter) { http.Error(w, "forbidden", http.StatusForbidden) }, orgName{login: "acme", forbidden: orgMaxForbid - 1}, "acme"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { c.answer(w) }))
			defer gh.Close()
			s, _ := ssoSessions(t, gh)
			s.randN = rand.New(rand.NewPCG(1, 2)).Int64N
			sess := s.sessions[testSID]
			now := time.Now()
			ids := []int64{1, 2, 3, 4, 5, 6, 7, 8}
			times := map[time.Time]bool{}
			for _, id := range ids {
				if got := s.nameOrg(context.Background(), sess, sess.token, id, now, c.prev); got != c.login {
					t.Fatalf("organization %d named %q, want %q", id, got, c.login)
				}
				until := sess.orgNames[id].until
				if until.Before(now.Add(orgUnknownTTL)) || !until.Before(now.Add(orgUnknownTTL+orgRetryJitter)) {
					t.Fatalf("organization %d asked about again at %v, want within [%v, %v)", id, until, now.Add(orgUnknownTTL), now.Add(orgUnknownTTL+orgRetryJitter))
				}
				times[until] = true
			}
			if len(times) < len(ids)/2 {
				t.Fatalf("retry times = %d different for %d organizations, want them spread", len(times), len(ids))
			}
		})
	}
}
