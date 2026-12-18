package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
)

// noLogin points the key directory at an empty one and clears every
// credential a CI job could have, so each test sets only its own.
func noLogin(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	old := keyDir
	t.Cleanup(func() { keyDir = old })
	keyDir = func() (string, error) { return filepath.Join(dir, "mergepace"), nil }
	for _, k := range []string{"MERGEPACE_URL", "MERGEPACE_TOKEN", "ACTIONS_ID_TOKEN_REQUEST_URL", "ACTIONS_ID_TOKEN_REQUEST_TOKEN"} {
		t.Setenv(k, "")
	}
}

// fakeRunner is a GitHub Actions runner's identity token endpoint.
func fakeRunner(t *testing.T, wantAudience string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "bearer REQ-TOKEN" || r.URL.Query().Get("api-version") != "2.0" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if got := r.URL.Query().Get("audience"); got != wantAudience {
			t.Errorf("audience %q, want %q", got, wantAudience)
		}
		io.WriteString(w, `{"count":1,"value":"ID-TOKEN-SECRET"}`)
	}))
}

// The job's identity token is traded for a start key, which runs one
// builder start; the identity token never reaches the agent or the output.
func TestCILoginWithIdentityToken(t *testing.T) {
	noLogin(t)
	f := &fakeWork{auth: map[string]string{}}
	h := f.handler(t)
	var sent string
	login := `{"token":"mpt_CISTART","start_id":"s-00c1000001","repo":"acme/app","role":"builder","tier":"strong"}`
	mp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/ci-login" {
			h.ServeHTTP(w, r)
			return
		}
		var body map[string]string
		json.NewDecoder(r.Body).Decode(&body)
		sent = body["token"]
		f.mu.Lock()
		f.calls = append(f.calls, r.URL.Path)
		f.auth[r.URL.Path] = r.Header.Get("Authorization")
		f.mu.Unlock()
		io.WriteString(w, login)
	}))
	defer mp.Close()
	runner := fakeRunner(t, mp.URL)
	defer runner.Close()
	t.Setenv("MERGEPACE_URL", mp.URL+"/")
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_URL", runner.URL+"/token?api-version=2.0")
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN", "REQ-TOKEN")
	var out bytes.Buffer
	var env []string
	w := &workCmd{agent: "./a", tiers: map[string]string{"standard": "", "light": "--small"}, name: "ci", out: &out, client: http.DefaultClient,
		run: func(_ context.Context, _, e []string, _ string, _ io.Writer) error { env = e; return nil }}
	if err := w.ciRun(context.Background(), "", ""); err != nil {
		t.Fatal(err)
	}
	if sent != "ID-TOKEN-SECRET" || f.auth["/api/v1/ci-login"] != "" {
		t.Fatalf("ci-login got token %q, Authorization %q", sent, f.auth["/api/v1/ci-login"])
	}
	// start_info is asked (this one doesn't know the start, so it takes
	// new work); with no worker key, the start key ends itself, which gives
	// its claim back (after saving a pushed branch, #6510).
	want := "/api/v1/ci-login /api/v1/starts/s-00c1000001 /api/v1/next /api/v1/work/end"
	if strings.Join(f.calls, " ") != want {
		t.Fatalf("calls %v, want %s", f.calls, want)
	}
	if f.auth["/api/v1/work/end"] != "Bearer mpt_CISTART" || f.auth["/api/v1/starts/s-00c1000001"] != "Bearer mpt_CISTART" {
		t.Fatalf("work/end with %q, start_info with %q", f.auth["/api/v1/work/end"], f.auth["/api/v1/starts/s-00c1000001"])
	}
	if f.auth["/api/v1/next"] != "Bearer mpt_CISTART" {
		t.Fatalf("next_task with %q", f.auth["/api/v1/next"])
	}
	all := strings.Join(env, "\n")
	if !strings.Contains(all, "MERGEPACE_TOKEN=mpt_CISTART") || !strings.Contains(all, "MERGEPACE_START_ID=s-00c1000001") ||
		strings.Contains(all, "REQ-TOKEN") || strings.Contains(all, "ACTIONS_ID_TOKEN_REQUEST") || strings.Contains(all, "ID-TOKEN-SECRET") {
		t.Fatalf("agent environment:\n%s", all)
	}
	if strings.Contains(out.String(), "ID-TOKEN-SECRET") || strings.Contains(out.String(), "REQ-TOKEN") {
		t.Fatalf("output shows a token:\n%s", out.String())
	}
	// The start is strong but this worker serves only light and standard.
	if !strings.Contains(out.String(), "Warning: this start is for a strong agent, but this worker serves only light, standard") {
		t.Fatalf("no warning about the tier:\n%s", out.String())
	}
	// A start for another role or repository than asked runs nothing, says
	// its start key went unused, and ends the key (it ends itself).
	f.calls = nil
	f.auth["/api/v1/work/end"] = ""
	if err := w.ciRun(context.Background(), "reviewer", ""); err == nil || !strings.Contains(err.Error(), "--role builder") || !strings.Contains(err.Error(), "start s-00c1000001) went unused and was ended") {
		t.Fatalf("other role: %v", err)
	}
	if f.auth["/api/v1/work/end"] != "Bearer mpt_CISTART" {
		t.Fatalf("the unused start key was ended with %q", f.auth["/api/v1/work/end"])
	}
	if err := w.ciRun(context.Background(), "", "acme/other"); err == nil || !strings.Contains(err.Error(), "--repo acme/app") || !strings.Contains(err.Error(), "went unused and was ended") {
		t.Fatalf("other repository: %v", err)
	}
	if want := "/api/v1/ci-login /api/v1/work/end /api/v1/ci-login /api/v1/work/end"; strings.Join(f.calls, " ") != want {
		t.Fatalf("calls after a mismatch: %v, want %s", f.calls, want)
	}
	// A start for a tier this worker serves runs without a warning.
	out.Reset()
	w.tiers["strong"] = "--big"
	if err := w.ciRun(context.Background(), "", ""); err != nil || strings.Contains(out.String(), "Warning") {
		t.Fatalf("served tier: %v\n%s", err, out.String())
	}
	// A start to fix a pull request (start_info says changes) fixes it and
	// takes no new work.
	f.calls = nil
	f.info = infoJSON("changes", 12, "ROLE TEXT")
	var stdin string
	w.run = func(_ context.Context, _, _ []string, in string, _ io.Writer) error { stdin = in; return nil }
	if err := w.ciRun(context.Background(), "", ""); err != nil {
		t.Fatal(err)
	}
	if want := "/api/v1/ci-login /api/v1/starts/s-00c1000001 /api/v1/work/end"; strings.Join(f.calls, " ") != want {
		t.Fatalf("changes start: calls %v, want %s", f.calls, want)
	}
	if !strings.HasPrefix(stdin, "ROLE TEXT\n\n") || !strings.Contains(stdin, "why.rule is changes") || !strings.Contains(stdin, "why.pr is 12") {
		t.Fatalf("changes start: the agent's text:\n%s", stdin)
	}
	// When start_info can't answer, the sign-in's own rule and pull
	// request say why: a changes start still fixes the pull request and
	// takes no new work.
	f.calls = nil
	f.info = ""
	login = `{"token":"mpt_CISTART","start_id":"s-00c1000001","repo":"acme/app","role":"builder","tier":"strong","rule":"changes","pr":12}`
	if err := w.ciRun(context.Background(), "", ""); err != nil {
		t.Fatal(err)
	}
	if want := "/api/v1/ci-login /api/v1/starts/s-00c1000001 /api/v1/work/end"; strings.Join(f.calls, " ") != want {
		t.Fatalf("changes start without start_info: calls %v, want %s", f.calls, want)
	}
	if !strings.Contains(stdin, "why.rule is changes") || !strings.Contains(stdin, "why.pr is 12") {
		t.Fatalf("changes start without start_info: the agent's text:\n%s", stdin)
	}
}

// MERGEPACE_URL with user:password@ signs in without them (not in the
// identity token's audience, not sent to Mergepace); plain http:// is
// refused unless the server is on this machine.
func TestCIServerAddress(t *testing.T) {
	noLogin(t)
	var authz string
	mp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authz = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusForbidden)
		io.WriteString(w, `{"error":"no"}`)
	}))
	defer mp.Close()
	runner := fakeRunner(t, mp.URL)
	defer runner.Close()
	t.Setenv("MERGEPACE_URL", strings.Replace(mp.URL, "http://", "http://user:SECRET-PASS@", 1))
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_URL", runner.URL+"/token?api-version=2.0")
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN", "REQ-TOKEN")
	w := &workCmd{agent: "./a", tiers: map[string]string{"standard": ""}, name: "ci", out: io.Discard, client: http.DefaultClient,
		run: func(context.Context, []string, []string, string, io.Writer) error { return nil }}
	err := w.ciRun(context.Background(), "", "")
	if err == nil || strings.Contains(err.Error(), "SECRET-PASS") || authz != "" {
		t.Fatalf("err %v, Authorization %q", err, authz)
	}
	for _, ok := range []string{"https://mergepace.example.com", "http://127.0.0.1:8080", "http://localhost:8080", "http://[::1]:8080"} {
		t.Setenv("MERGEPACE_URL", ok)
		if _, err := ciServer(); err != nil {
			t.Fatalf("%s: %v", ok, err)
		}
	}
	t.Setenv("MERGEPACE_URL", "http://u:SECRET-PASS@mergepace.example.com")
	t.Setenv("MERGEPACE_TOKEN", "mpt_REPOKEY")
	err = w.ciRun(context.Background(), "builder", "acme/app")
	if err == nil || !strings.Contains(err.Error(), "https://") || strings.Contains(err.Error(), "SECRET-PASS") {
		t.Fatalf("plain http: %v", err)
	}
}

// A busy server (429 or 503 with Retry-After) is asked once more; once only.
func TestCILoginRetriesOnce(t *testing.T) {
	oldSleep := ciSleep
	t.Cleanup(func() { ciSleep = oldSleep })
	ciSleep = func(context.Context, time.Duration) bool { return true }
	var calls int
	answers := []func(http.ResponseWriter){}
	mp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answers[calls](w)
		calls++
	}))
	defer mp.Close()
	busy := func(code int, after string) func(http.ResponseWriter) {
		return func(w http.ResponseWriter) {
			if after != "" {
				w.Header().Set("Retry-After", after)
			}
			w.WriteHeader(code)
			io.WriteString(w, `{"error":"busy"}`)
		}
	}
	ok := func(w http.ResponseWriter) {
		io.WriteString(w, `{"token":"mpt_S","start_id":"s-1","repo":"acme/app","role":"builder"}`)
	}
	server, _ := url.Parse(mp.URL)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for _, c := range []struct {
		name    string
		answers []func(http.ResponseWriter)
		calls   int
		ok      bool
	}{
		{"503 then ok", []func(http.ResponseWriter){busy(503, "1"), ok}, 2, true},
		{"429 then ok", []func(http.ResponseWriter){busy(429, "1"), ok}, 2, true},
		{"busy twice", []func(http.ResponseWriter){busy(429, "1"), busy(503, "1"), ok}, 2, false},
		{"no Retry-After", []func(http.ResponseWriter){busy(503, ""), ok}, 1, false},
		{"other refusal", []func(http.ResponseWriter){busy(403, "1"), ok}, 1, false},
		{"date wait", []func(http.ResponseWriter){busy(503, time.Now().Add(time.Hour).Format(http.TimeFormat)), ok}, 1, false},
		{"wait too long", []func(http.ResponseWriter){busy(503, "3600"), ok}, 1, false},
	} {
		calls, answers = 0, c.answers
		sk, err := ciLogin(ctx, http.DefaultClient, server, "ID")
		if calls != c.calls || (err == nil) != c.ok || (c.ok && sk.Token != "mpt_S") {
			t.Fatalf("%s: %d calls, %+v, %v", c.name, calls, sk, err)
		}
	}
}

// Mergepace refusing the identity token: its words, never the token.
func TestCILoginRefused(t *testing.T) {
	noLogin(t)
	mp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		io.WriteString(w, `{"error":"This run wasn't started by Mergepace, so it gets no key."}`)
	}))
	defer mp.Close()
	runner := fakeRunner(t, mp.URL)
	defer runner.Close()
	t.Setenv("MERGEPACE_URL", mp.URL)
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_URL", runner.URL+"/token?api-version=2.0")
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN", "REQ-TOKEN")
	ran := false
	w := &workCmd{agent: "./a", tiers: map[string]string{"standard": ""}, name: "ci", out: io.Discard, client: http.DefaultClient,
		run: func(context.Context, []string, []string, string, io.Writer) error { ran = true; return nil }}
	err := w.ciRun(context.Background(), "", "")
	if err == nil || ran || !strings.Contains(err.Error(), "wasn't started by Mergepace") || strings.Contains(err.Error(), "ID-TOKEN-SECRET") {
		t.Fatalf("err %v, ran %v", err, ran)
	}
	// The runner refusing (no id-token: write) says what to change.
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN", "WRONG")
	if err := w.ciRun(context.Background(), "", ""); err == nil || !strings.Contains(err.Error(), "id-token: write") {
		t.Fatalf("runner refused: %v", err)
	}
}

// Without identity tokens, MERGEPACE_TOKEN is the key for one start of the
// role and repository given.
func TestCIFallbackToMergepaceToken(t *testing.T) {
	noLogin(t)
	f := &fakeWork{auth: map[string]string{}}
	mp := httptest.NewServer(f.handler(t))
	defer mp.Close()
	t.Setenv("MERGEPACE_URL", mp.URL)
	t.Setenv("MERGEPACE_TOKEN", "mpt_REPOKEY")
	var env []string
	w := &workCmd{agent: "./a", tiers: map[string]string{"standard": ""}, name: "ci", out: io.Discard, client: http.DefaultClient,
		run: func(_ context.Context, _, e []string, _ string, _ io.Writer) error { env = e; return nil }}
	if err := w.ciRun(context.Background(), "", "acme/app"); err == nil || !strings.Contains(err.Error(), "--role") {
		t.Fatalf("no role: %v", err)
	}
	if err := w.ciRun(context.Background(), "builder", ""); err == nil || !strings.Contains(err.Error(), "--repo") {
		t.Fatalf("no repository: %v", err)
	}
	if len(f.calls) != 0 {
		t.Fatalf("calls before a role and repository: %v", f.calls)
	}
	if err := w.ciRun(context.Background(), "builder", "acme/app"); err != nil {
		t.Fatal(err)
	}
	if strings.Join(f.calls, " ") != "/api/v1/next /api/v1/release" || f.auth["/api/v1/next"] != "Bearer mpt_REPOKEY" {
		t.Fatalf("calls %v, keys %v", f.calls, f.auth)
	}
	if !strings.Contains(strings.Join(env, "\n"), "MERGEPACE_TOKEN=mpt_REPOKEY") {
		t.Fatalf("agent environment: %v", env)
	}
}

// Nothing to sign in with: the error says what to set.
func TestCINoCredentials(t *testing.T) {
	noLogin(t)
	err := runWork([]string{"--once", "--agent", "./a"})
	if !errors.Is(err, errNoCICredentials) {
		t.Fatalf("err %v", err)
	}
	for _, want := range []string{"mergepace login", "id-token: write", "MERGEPACE_URL", "MERGEPACE_TOKEN"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error doesn't mention %s: %v", want, err)
		}
	}
	// Without --once there is no CI sign-in: it asks for mergepace login.
	if err := runWork([]string{"--agent", "./a"}); err == nil || !strings.Contains(err.Error(), "mergepace login") {
		t.Fatalf("without --once: %v", err)
	}
}

// A local login wins over anything in the environment.
func TestCILocalLoginFirst(t *testing.T) {
	noLogin(t)
	if loggedIn("") {
		t.Fatal("logged in with an empty key directory")
	}
	if _, err := saveKey(workerKey{Server: "http://127.0.0.1:1", Token: "mpt_W", Role: "builder", Repos: []string{"acme/app"}, Expires: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if !loggedIn("") || !loggedIn("builder") || loggedIn("reviewer") {
		t.Fatal("loggedIn doesn't see the saved key")
	}
}

func TestValidRepoNameOwnerAndName(t *testing.T) {
	for s, want := range map[string]bool{
		"acme/app": true, "Acme-Co/my_app.v2": true, "a/b": true,
		"-acme/app": false, "acme-/app": false, "ac me/app": false, "name_corp/app": true, "acme.x/app": false,
		"acme/": false, "/app": false, "acme/a b": false, "acme/a/b": false,
		"acme/..": false, "acme": false, "acme/app;x": false,
	} {
		if got := validRepoName(s); got != want {
			t.Errorf("validRepoName(%q) = %v, want %v", s, got, want)
		}
	}
}

// The http warning at start-up is for a server that takes connections from
// other machines; the rule for "this machine" is auth.ThisMachine.
func TestListensOnlyHere(t *testing.T) {
	t.Parallel()
	for addr, want := range map[string]bool{
		"127.0.0.1:8080": true, "localhost:8080": true, "[::1]:8080": true,
		":8080": false, "0.0.0.0:8080": false, "[::]:8080": false, "10.0.0.5:8080": false, "127.0.0.1": false,
	} {
		if got := listensOnlyHere(addr); got != want {
			t.Errorf("listensOnlyHere(%q) = %v, want %v", addr, got, want)
		}
	}
}

// A CI job sends its key over http only to this machine.
func TestCIServerHTTPOnlyHere(t *testing.T) {
	for raw, ok := range map[string]bool{
		"http://127.0.0.1:8080": true, "http://localhost:8080": true, "http://[::1]:8080": true,
		"http://mergepace.example": false, "https://mergepace.example": true,
	} {
		t.Setenv("MERGEPACE_URL", raw)
		if _, err := ciServer(); (err == nil) != ok {
			t.Errorf("ciServer with MERGEPACE_URL=%s: err %v, want ok %v", raw, err, ok)
		}
	}
}

// #2438: a CI job runs a planner start (from the identity token, or with a
// planner key in MERGEPACE_TOKEN and --role planner); a role Mergepace
// doesn't know is still refused, either way.
func TestCIPlannerRole(t *testing.T) {
	noLogin(t)
	f := &fakeWork{auth: map[string]string{}}
	h := f.handler(t)
	login := `{"token":"mpt_CISTART","start_id":"s-00c1000002","repo":"acme/app","role":"planner","tier":"standard"}`
	mp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/ci-login" {
			h.ServeHTTP(w, r)
			return
		}
		io.WriteString(w, login)
	}))
	defer mp.Close()
	runner := fakeRunner(t, mp.URL)
	defer runner.Close()
	t.Setenv("MERGEPACE_URL", mp.URL)
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_URL", runner.URL+"/token?api-version=2.0")
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN", "REQ-TOKEN")
	var out bytes.Buffer
	w := &workCmd{agent: "./a", tiers: map[string]string{"standard": ""}, name: "ci", out: &out, client: http.DefaultClient,
		run: func(context.Context, []string, []string, string, io.Writer) error { return nil }}
	if err := w.ciRun(context.Background(), "planner", ""); err != nil {
		t.Fatalf("planner start: %v", err)
	}
	if !strings.Contains(out.String(), "as a planner for acme/app (start s-00c1000002)") {
		t.Fatalf("planner start:\n%s", out.String())
	}
	login = `{"token":"mpt_CISTART","start_id":"s-00c1000002","repo":"acme/app","role":"boss","tier":"standard"}`
	if err := w.ciRun(context.Background(), "", ""); err == nil || !strings.Contains(err.Error(), "no usable start key") {
		t.Fatalf("unknown role from the sign-in: %v", err)
	}

	// Without identity tokens: the key in MERGEPACE_TOKEN, with --role.
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_URL", "")
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN", "")
	t.Setenv("MERGEPACE_TOKEN", "mpt_PLANNERKEY")
	if err := w.ciRun(context.Background(), "boss", "acme/app"); err == nil || !strings.Contains(err.Error(), "--role builder, --role reviewer or --role planner") {
		t.Fatalf("unknown role with MERGEPACE_TOKEN: %v", err)
	}
	out.Reset()
	if err := w.ciRun(context.Background(), "planner", "acme/app"); err != nil {
		t.Fatalf("planner key: %v", err)
	}
	if !strings.Contains(out.String(), "Working as a planner on acme/app") {
		t.Fatalf("planner key:\n%s", out.String())
	}
}

// An access key for one repository names it: ciRun needs no --repo then.
func TestCIRepoFromKey(t *testing.T) {
	noLogin(t)
	f := &fakeWork{auth: map[string]string{}}
	mp := httptest.NewServer(f.handler(t))
	defer mp.Close()
	t.Setenv("MERGEPACE_URL", mp.URL)
	s, err := agenttoken.NewSigner(strings.Repeat("0123456789abcdef", 4))
	if err != nil {
		t.Fatal(err)
	}
	key, _, err := s.Make("acme/app", "octo", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MERGEPACE_TOKEN", key)
	var out strings.Builder
	w := &workCmd{agent: "./a", tiers: map[string]string{"standard": ""}, name: "ci", out: &out, client: http.DefaultClient,
		run: func(_ context.Context, _, _ []string, _ string, _ io.Writer) error { return nil }}
	if err := w.ciRun(context.Background(), "builder", ""); err != nil {
		t.Fatalf("key names the repository, no --repo: %v", err)
	}
	if !strings.Contains(out.String(), "on acme/app") {
		t.Errorf("output: %q", out.String())
	}
}
