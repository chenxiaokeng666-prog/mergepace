package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/dispatch"
	"github.com/mergepace/mergepace/internal/duework"
	"github.com/mergepace/mergepace/internal/ghapp"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/integration/sign"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/store"
)

// #4919: the whole of requests mode (#4895) in one test. Server copies run
// with MERGEPACE_BACKGROUND=requests on one database and a fake clock that
// moves only when the test moves it; no timer fires. Only requests and
// POST /internal/tick drive them.

const (
	reqsTick     = "tick-secret-for-the-test"
	reqsHook     = "hook-secret-for-the-test-0123456789"
	reqsAPI      = "api-token-for-the-test"
	reqsTokKey   = "token-key-for-the-test-0123456789abcdef"
	reqsRepo     = "acme/app1"
	reqsKindName = "reqtest"
)

// reqsKind is the launcher kind the test registers once: it records every
// start instead of calling an address. The registry is package-wide and this
// test runs in parallel, so the Once and the unique name are what make it
// safe: a test that copies this needs both.
var reqsKind = sync.OnceValue(func() *launcher.Fake {
	f := &launcher.Fake{KindName: reqsKindName}
	launcher.Register(f)
	return f
})

// reqsHost is the fake git host: the shared sample, plus a record of what
// is asked of it and which commits got a check run.
type reqsHost struct {
	*hostCounts
	mu     sync.Mutex
	paths  []string       // every request, as "METHOD /path", in order
	checks map[string]int // head SHA → check runs posted on it
}

func (h *reqsHost) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	h.paths = append(h.paths, r.Method+" "+r.URL.Path)
	h.mu.Unlock()
	if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/check-runs") {
		var run struct {
			HeadSHA string `json:"head_sha"`
		}
		json.NewDecoder(r.Body).Decode(&run)
		h.mu.Lock()
		if h.checks == nil {
			h.checks = map[string]int{}
		}
		h.checks[run.HeadSHA]++
		h.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		io.WriteString(w, `{"id":77,"name":"mergepace","status":"completed"}`)
		return
	}
	h.hostCounts.ServeHTTP(w, r)
}

// mark is how many requests the host has seen so far; saw says whether any
// since mark was "METHOD /path".
func (h *reqsHost) mark() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.paths)
}

func (h *reqsHost) saw(since int, call string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Contains(h.paths[since:], call)
}

// checked is how many check runs were posted in all, and on how many
// different commits.
func (h *reqsHost) checked() (runs, commits int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, n := range h.checks {
		runs += n
	}
	return runs, len(h.checks)
}

// reqsCopy builds one server copy in requests mode.
func reqsCopy(t *testing.T, ts *httptest.Server, dbURL string, clock *fakeClock) *serverParts {
	t.Helper()
	quiet := slog.New(slog.DiscardHandler)
	key, err := restartKey()
	if err != nil {
		t.Fatal(err)
	}
	gh := &github.Client{BaseURL: ts.URL, HTTP: githubtest.HTTP(ts), Log: quiet, Now: clock.Now}
	ghApp := ghapp.New(99, key, ts.URL)
	ghApp.Now = clock.Now
	ghApp.HTTP = githubtest.HTTP(ts)
	env := map[string]string{
		tickSecretEnv:              reqsTick,
		"MERGEPACE_WEBHOOK_SECRET": reqsHook,
		"MERGEPACE_API_TOKEN":      reqsAPI,
		"MERGEPACE_TOKEN_KEY":      reqsTokKey,
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	parts, err := buildServer(ctx, serverInputs{Cfg: config.Default(), DatabaseURL: dbURL, Now: clock.Now, GH: gh, App: ghApp, Log: quiet,
		Getenv: func(k string) string { return env[k] }, Background: duework.Requests})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(parts.Persister.close)
	return parts
}

func (p *serverParts) do(t *testing.T, method, path string, hdr map[string]string, body []byte) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req.Host = "localhost"
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	p.Handler.ServeHTTP(rec, req)
	b, _ := io.ReadAll(rec.Body)
	return rec.Code, string(b)
}

// tick calls POST /internal/tick and says how many jobs it ran.
func (p *serverParts) tick(t *testing.T) int {
	t.Helper()
	code, body := p.do(t, http.MethodPost, "/internal/tick", map[string]string{"Authorization": "Bearer " + reqsTick}, nil)
	if code != http.StatusOK {
		t.Fatalf("tick answered %d: %s", code, body)
	}
	var a struct {
		Ran, Failed int
	}
	if err := json.Unmarshal([]byte(strings.ToLower(body)), &a); err != nil {
		t.Fatalf("tick answered %q: %v", body, err)
	}
	if a.Failed != 0 {
		// A job that ran out of time (a slow machine) is tried again at
		// its next turn: ticksUntil allows for it.
		t.Logf("%d of a tick's jobs failed: %s", a.Failed, body)
	}
	return a.Ran
}

// ticksUntil moves the fake clock a minute and ticks copy p, up to rounds
// times, until done says so: a job that failed once waits a minute of fake
// time, and a slow machine's first try may time out, so the test never
// depends on one try.
func ticksUntil(t *testing.T, p *serverParts, clock *fakeClock, what string, done func() bool) {
	t.Helper()
	for i := 0; i < 6; i++ {
		if done() {
			return
		}
		clock.Advance(time.Minute)
		p.tick(t)
	}
	if !done() {
		t.Fatalf("after 6 ticks (a fake minute apart): %s", what)
	}
}

func reqsHookSend(t *testing.T, p *serverParts, event string, payload any) (int, string) {
	t.Helper()
	b, _ := json.Marshal(payload)
	return p.do(t, http.MethodPost, "/webhooks/github", map[string]string{
		"X-GitHub-Event":      event,
		"X-GitHub-Delivery":   "d-" + event,
		"X-Hub-Signature-256": sign.Sign([]byte(reqsHook), b),
		"Content-Type":        "application/json",
	}, b)
}

func TestRequestsModeEndToEnd(t *testing.T) {
	t.Parallel()
	url := emptyDatabase(t)
	clock := &fakeClock{t: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)}
	host := &reqsHost{hostCounts: &hostCounts{sample: &githubtest.Sample{Now: clock.Now, Repos: []string{reqsRepo}, Tasks: restartTasks, Pulls: restartPulls}}}
	ts := githubtest.NewServer(t, host)
	fake := reqsKind()
	ctx := context.Background()
	db, err := store.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	savedWork := func() []store.WebhookWork {
		rows, err := db.DueWebhookWork(ctx, clock.Now().Add(48*time.Hour), 50)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	waitingHandoffs := func() []string {
		repos, err := db.HandoffRepos(ctx, clock.Now().Add(time.Hour), clock.Now().Add(time.Hour), 10)
		if err != nil {
			t.Fatal(err)
		}
		return repos
	}
	starts := func() int {
		n := 0
		for _, c := range fake.Calls() {
			if c.Launcher.Repo == reqsRepo {
				n++
			}
		}
		return n
	}

	one := reqsCopy(t, ts, url, clock)
	two := reqsCopy(t, ts, url, clock)
	repoObj := map[string]any{"full_name": reqsRepo, "default_branch": "main"}
	install := map[string]any{"id": 1}

	// An agent is dispatched: a launcher is added through a request, and a
	// tick starts an agent for the repository's first task.
	code, body := one.do(t, http.MethodPost, "/api/v1/launchers", map[string]string{"Authorization": "Bearer " + reqsAPI, "Content-Type": "application/json"},
		[]byte(`{"repo":"`+reqsRepo+`","kind":"`+reqsKindName+`","role":"builder","url":"https://agents.example.test/start"}`))
	if code != http.StatusCreated {
		t.Fatalf("adding the launcher answered %d: %s", code, body)
	}
	ticksUntil(t, one, clock, "no agent was started", func() bool { return starts() > 0 })

	// A merge check is swept: nothing but ticks reads the open pull
	// requests, and each gets its check run.
	ticksUntil(t, one, clock, "not every open pull request got a check run", func() bool { _, c := host.checked(); return c == restartPulls })

	// A webhook's work finishes inside the request: a failed run on main
	// is read from the git host before the reply. Its follow-up (the
	// dispatcher's look after the burst settles) is saved for a later tick.
	at := host.mark()
	run := map[string]any{"id": 5, "name": "ci", "status": "completed", "conclusion": "failure", "head_branch": "main", "head_sha": "m9", "run_attempt": 1,
		"created_at": "2026-11-30T11:59:00Z", "updated_at": "2026-11-30T11:59:30Z", "run_started_at": "2026-11-30T11:59:00Z", "event": "push"}
	if code, body = reqsHookSend(t, one, "workflow_run", map[string]any{"action": "completed", "repository": repoObj, "workflow_run": run, "installation": install}); code/100 != 2 {
		t.Fatalf("the workflow_run delivery answered %d: %s", code, body)
	}
	if !host.saw(at, "GET /repos/"+reqsRepo+"/commits/main/status") {
		t.Error("the delivery's work (reading main's result) didn't run before its reply")
	}
	work := savedWork()
	if len(work) != 1 || work[0].Kind != "kick" || !work[0].Due.After(clock.Now()) {
		t.Fatalf("saved webhook work after the delivery = %+v; want only the dispatcher's later look", work)
	}
	before := starts()
	ticksUntil(t, one, clock, "the saved follow-up didn't run", func() bool { return len(savedWork()) == 0 })
	ticksUntil(t, one, clock, "the follow-up didn't start another agent", func() bool { return starts() > before })

	// The dispatcher's own backstop is a job too: its last run is saved, and
	// a tick an hour later runs it again.
	lastLook := func() time.Time {
		p, _, err := db.DuePairOf(ctx, dispatch.JobBackstop, reqsRepo)
		if err != nil {
			t.Fatal(err)
		}
		return p.LastRun
	}
	// The first run may need more than one tick (a job that timed out waits
	// a fake minute), so wait until it is saved before moving an hour on.
	ticksUntil(t, one, clock, "the dispatcher's backstop never saved a run", func() bool { return !lastLook().IsZero() })
	clock.Advance(time.Hour)
	if last := lastLook(); last.IsZero() || !last.Before(clock.Now().Add(-time.Hour+time.Second)) {
		t.Errorf("the dispatcher's backstop last ran at %s; want a saved run an hour before %s", last, clock.Now())
	}
	one.tick(t)
	if last := lastLook(); !last.Equal(clock.Now()) {
		t.Errorf("after a tick an hour later the dispatcher's backstop last ran at %s; want it run at %s", last, clock.Now())
	}

	// Work is handed from one copy to the other: a delivery for this
	// repository reaches copy two, whose neighbour leads it, so it is saved
	// in the database, and the leader takes it from there at its next tick,
	// with no connection held between them.
	pr := map[string]any{"number": 101, "title": "Pull 1", "state": "closed", "merged": true, "merged_at": "2026-11-30T12:00:00Z", "user": map[string]any{"login": "bot"},
		"head": map[string]any{"ref": "claude/x1", "sha": "s1", "repo": map[string]any{"full_name": reqsRepo}},
		"base": map[string]any{"ref": "main", "repo": map[string]any{"full_name": reqsRepo}}}
	code, body = reqsHookSend(t, two, "pull_request", map[string]any{"action": "closed", "repository": repoObj, "pull_request": pr, "installation": install})
	if code != http.StatusAccepted {
		t.Fatalf("a delivery to the other copy answered %d: %s; want it passed on (202)", code, body)
	}
	if got := waitingHandoffs(); len(got) != 1 {
		t.Fatalf("handoffs waiting after the delivery = %v; want one, for the leader", got)
	}
	one.tick(t)
	if got := waitingHandoffs(); len(got) != 0 {
		t.Errorf("handoffs waiting after the leader's tick = %v; want none", got)
	}

	// State is saved: a third copy, started now on the same database, sees
	// the launcher with its start, and a tick on it posts no check again.
	runs, _ := host.checked()
	three := reqsCopy(t, ts, url, clock)
	code, body = three.do(t, http.MethodGet, "/api/v1/launchers?repo="+reqsRepo, map[string]string{"Authorization": "Bearer " + reqsAPI}, nil)
	if code != http.StatusOK || !strings.Contains(body, reqsKindName) || !strings.Contains(body, "last_start") {
		t.Errorf("the third copy lists the launchers as %d %s; want the saved launcher with its last start", code, body)
	}
	clock.Advance(time.Minute)
	if three.tick(t) == 0 {
		t.Error("the third copy's tick ran no job")
	}
	if now, _ := host.checked(); now != runs {
		t.Errorf("the third copy posted %d check runs again; want the saved ones used", now-runs)
	}
}
