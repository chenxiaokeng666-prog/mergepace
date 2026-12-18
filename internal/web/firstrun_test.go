package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/auth"
	"github.com/mergepace/mergepace/internal/codehost"
	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/ghapp"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/lease"
	"github.com/mergepace/mergepace/internal/route"
	"github.com/mergepace/mergepace/internal/settings"
	"github.com/mergepace/mergepace/internal/setupcheck"
)

// firstHost plays GitHub for a fresh account: nothing installed until
// installed is set, then acme/app; it records the labels created.
type firstHost struct {
	installed atomic.Bool
	perm      atomic.Value // the person's permission on acme/app
	labels    atomic.Int32 // labels created
	installs  atomic.Int32 // reads of the person's installations
	second    atomic.Bool  // acme/two is installed too
	many      atomic.Bool  // installation 7 holds 250 more repositories (acme/rNNN)
	noIssues  atomic.Bool  // installation 7 hasn't accepted Issues: write
	apps      atomic.Int32 // reads of the App's own permissions
	lookups   atomic.Int32 // reads of acme/app's installation
	rules     atomic.Bool  // acme/app's branch rules can be read (none require Mergepace's check)
}

func (h *firstHost) serve(w http.ResponseWriter, r *http.Request) {
	switch p := r.URL.Path; {
	case p == "/login/oauth/access_token":
		r.ParseForm()
		if r.Form.Get("code") != "good" {
			io.WriteString(w, `{"error":"bad_verification_code"}`)
			return
		}
		io.WriteString(w, `{"access_token":"ghu_user","expires_in":28800}`)
	case p == "/user":
		io.WriteString(w, `{"login":"octo","id":1}`)
	case p == "/user/installations":
		h.installs.Add(1)
		if !h.installed.Load() {
			io.WriteString(w, `{"installations":[]}`)
			return
		}
		io.WriteString(w, `{"installations":[{"id":7}]}`)
	case p == "/user/installations/7/repositories":
		if h.many.Load() {
			// acme/app, then acme/r000…acme/r249, 100 a page.
			names := []string{"acme/app"}
			for i := range 250 {
				names = append(names, fmt.Sprintf("acme/r%03d", i))
			}
			page, _ := strconv.Atoi(r.URL.Query().Get("page"))
			page = max(page, 1)
			lo, hi := min((page-1)*100, len(names)), min(page*100, len(names))
			var b strings.Builder
			for i, n := range names[lo:hi] {
				if i > 0 {
					b.WriteString(",")
				}
				fmt.Fprintf(&b, `{"full_name":%q}`, n)
			}
			io.WriteString(w, `{"repositories":[`+b.String()+`]}`)
			return
		}
		if h.second.Load() {
			io.WriteString(w, `{"repositories":[{"full_name":"acme/app"},{"full_name":"acme/two"}]}`)
			return
		}
		io.WriteString(w, `{"repositories":[{"full_name":"acme/app"}]}`)
	case p == "/app":
		h.apps.Add(1)
		io.WriteString(w, `{"slug":"mergepace","permissions":{"issues":"write","contents":"read"}}`)
	case p == "/repos/acme/app/installation":
		h.lookups.Add(1)
		if !h.installed.Load() {
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
			return
		}
		if h.noIssues.Load() {
			io.WriteString(w, `{"id":7,"permissions":{"issues":"read","contents":"read"}}`)
			return
		}
		io.WriteString(w, `{"id":7,"permissions":{"issues":"write","contents":"read"}}`)
	case p == "/repos/other/secret/installation":
		http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
	case p == "/app/installations/7/access_tokens":
		io.WriteString(w, `{"token":"ghs_x","expires_at":"2099-01-01T00:00:00Z"}`)
	case p == "/repos/acme/app/collaborators/octo/permission":
		io.WriteString(w, `{"permission":"`+h.perm.Load().(string)+`","user":{"id":1}}`)
	case p == "/repos/acme/app" && r.Method == http.MethodGet:
		io.WriteString(w, `{"default_branch":"main","id":42}`)
	case p == "/repos/acme/app/rules/branches/main" && h.rules.Load():
		io.WriteString(w, `[]`)
	// What a strict CI read (CommitCIFor) reads besides the check runs
	// (#1755): no statuses, no check suite running, main not protected.
	case strings.HasPrefix(p, "/repos/acme/app/commits/") && strings.HasSuffix(p, "/statuses"):
		io.WriteString(w, `[]`)
	case strings.HasPrefix(p, "/repos/acme/app/commits/") && strings.HasSuffix(p, "/check-suites"):
		io.WriteString(w, `{"total_count":0,"check_suites":[]}`)
	case p == "/repos/acme/app/branches/main":
		io.WriteString(w, `{"name":"main","protected":false}`)
	case p == "/repos/acme/app/issues" || p == "/repos/acme/app/pulls":
		io.WriteString(w, `[]`) // a new repository: no task yet
	case p == "/repos/acme/app/labels" && r.Method == http.MethodPost:
		h.labels.Add(1)
		w.WriteHeader(http.StatusCreated)
		io.WriteString(w, `{"name":"agent-ready"}`)
	default:
		http.NotFound(w, r)
	}
}

// firstFiles is the repository's own .mergepace.yml, changeable; its head
// follows the file, as a push would move it.
type firstFiles struct {
	mu    sync.Mutex
	file  string
	found bool
	heads int // DefaultHead calls
	// changed runs after set: firstApp moves the server's clock past
	// firstRunHeadFresh, as if the page's next check came after it.
	changed func()
}

func (f *firstFiles) set(file string, found bool) {
	f.mu.Lock()
	f.file, f.found = file, found
	changed := f.changed
	f.mu.Unlock()
	if changed != nil {
		changed()
	}
}

func (f *firstFiles) headReads() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.heads
}

func (f *firstFiles) DefaultHead(context.Context, string, string) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.heads++
	h := sha256.Sum256([]byte(f.file + strings.Repeat("!", map[bool]int{true: 1}[f.found])))
	return "main", hex.EncodeToString(h[:8]), nil
}

func (f *firstFiles) ReadFile(context.Context, string, string, string, string) ([]byte, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return []byte(f.file), f.found, nil
}

// firstClock is the server's clock in firstApp: the real time, moved on
// by a test.
type firstClock struct{ ahead atomic.Int64 }

func (c *firstClock) now() time.Time      { return time.Now().Add(time.Duration(c.ahead.Load())) }
func (c *firstClock) add(d time.Duration) { c.ahead.Add(int64(d)) }

// firstSetup is a Setup source whose task label row a test changes.
type firstSetup struct {
	mu    sync.Mutex
	label setupcheck.Row
}

func (f *firstSetup) set(r setupcheck.Row) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.label = r
}

func (f *firstSetup) Latest(string) ([]setupcheck.Row, time.Time, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return []setupcheck.Row{f.label}, time.Now(), true
}

// labelMissingRow and labelThereRow are the task label row, as the Setup
// checks write it.
var (
	labelMissingRow = setupcheck.Row{Key: setupcheck.KeyTaskLabel, State: setupcheck.Problem, Problem: setupcheck.ProblemNoTaskLabel, Label: "agent-ready",
		Detail: "Agents take open issues labelled agent-ready, and none have it yet. Mergepace can create the label; then add it to the issues agents may work on."}
	labelThereRow = setupcheck.Row{Key: setupcheck.KeyTaskLabel, State: setupcheck.Done, Label: "agent-ready", Detail: "agent-ready"}
)

// firstApp is a server with sign-in and the GitHub App, on firstHost.
func firstApp(t *testing.T) (*httptest.Server, *Server, *firstHost, *firstFiles, *firstSetup) {
	t.Helper()
	h := &firstHost{}
	h.perm.Store("admin")
	gh := httptest.NewTLSServer(http.HandlerFunc(h.serve))
	t.Cleanup(gh.Close)
	key := testAppKey(t)
	app := appAt(t, "https://api.github.com", gh, key)
	client := &github.Client{BaseURL: gh.URL, HTTP: githubtest.HTTP(gh), RepoToken: app.RepoToken}
	s, err := New(client, config.Default(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	store, _ := lease.Open("")
	s.Settings = &settings.Store{Base: config.Default()}
	s.Router = &route.Router{Src: client, Leases: store, Config: config.Default(), ConfigFor: byName(s.Settings), Now: time.Now}
	s.App = app
	s.Tokens, _ = agenttoken.NewSigner(testKey)
	clock := &firstClock{}
	s.Now = clock.now
	files := &firstFiles{changed: func() { clock.add(firstRunHeadFresh) }}
	s.RepoFiles = files
	setup := &firstSetup{label: labelMissingRow}
	s.Setup = setup
	site := httptest.NewUnstartedServer(nil)
	s.Auth, err = auth.New(auth.Config{ClientID: "cid", ClientSecret: "sec", PublicURL: "http://" + site.Listener.Addr().String(),
		GitHubURL: gh.URL, APIURL: gh.URL, HTTP: gh.Client()})
	if err != nil {
		t.Fatal(err)
	}
	site.Config.Handler = s.Handler()
	site.Start()
	t.Cleanup(site.Close)
	return site, s, h, files, setup
}

// pageOK gets u and fails unless it answers 200.
func pageOK(t *testing.T, c *http.Client, u string) string {
	t.Helper()
	code, body := get(t, c, u)
	if code != http.StatusOK {
		t.Fatalf("%s: %d\n%s", u, code, body)
	}
	return body
}

// stepNow is the first run's step to do now, as the page marks it.
func stepNow(t *testing.T, body string) string {
	t.Helper()
	i := strings.Index(body, `aria-current="step"`)
	if i < 0 {
		return ""
	}
	j := strings.LastIndex(body[:i], `id="step-`)
	if j < 0 {
		t.Fatalf("a step is current but has no id\n%s", body)
	}
	id := body[j+len(`id="step-`):]
	return id[:strings.Index(id, `"`)]
}

// onboarding is the onboarding_step events recorded, by step.
func onboarding(s *Server) map[string]bool {
	out := map[string]bool{}
	list, _ := s.Events.Pending()
	for _, e := range list {
		if e.Kind == events.OnboardingStep {
			out[e.Detail] = true
		}
	}
	return out
}

// A fresh account walks the four steps, the page following the facts.
func TestFirstRunWalksAllFourSteps(t *testing.T) {
	t.Parallel()

	site, s, h, files, setup := firstApp(t)
	browser, _ := signIn(t, site, "good")

	// Step 1: nothing installed yet.
	body := pageOK(t, browser, site.URL+"/")
	if !strings.Contains(body, "Welcome to Mergepace") || stepNow(t, body) != stepCode ||
		!strings.Contains(body, `href="https://github.com/apps/mergepace/installations/new"`) ||
		!strings.Contains(body, "Opens after step 1.") {
		t.Fatalf("step 1\n%s", body)
	}

	// Installed: GitHub comes back to /installed, which skips the cached
	// (empty) list.
	h.installed.Store(true)
	if body := pageOK(t, browser, site.URL+"/"); !strings.Contains(body, "Welcome to Mergepace") {
		t.Fatalf("the list is cached for five minutes, so / still shows step 1\n%s", body)
	}
	body = pageOK(t, browser, site.URL+"/installed?setup_action=install&installation_id=7")
	if !strings.Contains(body, "Mergepace is installed on acme/app.") || stepNow(t, body) != stepWork {
		t.Fatalf("back from GitHub\n%s", body)
	}
	// Step 2: one button opens the pull request; nothing written before it.
	want := `action="/r/acme/app/settings-change?change=create-label&amp;back=%2F"`
	if !strings.Contains(body, want) || !strings.Contains(body, "Open the pull request") || !strings.Contains(body, "it writes nothing before that change is in") {
		t.Fatalf("step 2 should open the pull request\n%s", body)
	}
	if strings.Contains(body, "Open the settings change") || strings.Contains(body, `aria-label="Lines to add"`) {
		t.Fatalf("copy steps shown by default\n%s", body)
	}
	if h.labels.Load() != 0 {
		t.Fatal("Mergepace wrote before the change landed")
	}

	// The change lands: the label is made, once, and step 3 opens.
	files.set(config.CreateLabelLines, true)
	body = pageOK(t, browser, site.URL+"/r/acme/app/setup")
	// An admin's step 3 is "Set up my team": the list before saving on
	// Agents, which goes on into "Add agents".
	if h.labels.Load() != 1 || stepNow(t, body) != stepAgent || !strings.Contains(body, `href="/r/acme/app/agents?team=set_up#team">Set up my team</a>`) {
		t.Fatalf("after the change: %d labels made\n%s", h.labels.Load(), body)
	}
	pageOK(t, browser, site.URL+"/r/acme/app/setup")
	if h.labels.Load() != 1 {
		t.Fatalf("the label was made %d times", h.labels.Load())
	}
	setup.set(labelThereRow) // Setup's own check catches up

	// Step 3 → 4: a worker key was made; the page waits for the computer.
	s.Events.Add(events.Event{Repo: "acme/app", Kind: events.WorkerKeyMade, Agent: "octo", Detail: "builder"})
	body = pageOK(t, browser, site.URL+"/r/acme/app/setup")
	if stepNow(t, body) != stepCheck || !strings.Contains(body, "Waiting for your computer…") ||
		!strings.Contains(body, `hx-get="/start/part?repo=acme/app&amp;open=check"`) {
		t.Fatalf("step 4 waiting\n%s", body)
	}

	// Connected: the agent asks for work and gets none (there is no task
	// yet), and "Write a first task" is offered.
	tok, _, _ := listed(t, s)(s.Tokens.Make("acme/app", "octo", time.Now()))
	if code, out := call(t, "POST", site.URL+"/api/v1/next", tok, `{"repo":"acme/app","agent":"octo/builder-1"}`); code != http.StatusOK ||
		!strings.Contains(out, "no_free_task") {
		t.Fatalf("next_task: %d %s", code, out)
	}
	body = pageOK(t, browser, site.URL+"/start/part?repo=acme/app&open=check")
	if !strings.Contains(body, "octo/builder-1 is connected.") || !strings.Contains(body, `action="/start/task"`) ||
		!strings.Contains(body, "Write a first task ↗") {
		t.Fatalf("connected\n%s", body)
	}

	// Taken: the check opens the Overview.
	s.Events.Add(events.Event{Repo: "acme/app", Kind: events.ClaimGranted, Agent: "octo/builder-1", Task: "#12"})
	req, _ := http.NewRequest(http.MethodGet, site.URL+"/start/part?repo=acme/app&open=check", nil)
	req.Header.Set("HX-Request", "true")
	resp, err := browser.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.Header.Get("HX-Redirect") != "/r/acme/app" || !strings.Contains(string(b), "octo/builder-1 took #12.") {
		t.Fatalf("taken: redirect %q\n%s", resp.Header.Get("HX-Redirect"), b)
	}

	// Done: the home page hides it (with one repository it opens that
	// repository instead); /start (from Help) still shows it.
	home := &http.Client{Jar: browser.Jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if resp, err := home.Get(site.URL + "/"); err != nil {
		t.Fatal(err)
	} else {
		hb, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusFound || strings.Contains(string(hb), "Get started with") {
			t.Fatalf("the first run should hide once done: %d\n%s", resp.StatusCode, hb)
		}
	}
	if body := pageOK(t, browser, site.URL+"/r/acme/app/setup"); !strings.Contains(body, "Every step is done.") || stepNow(t, body) != "" {
		t.Fatalf("setup once done\n%s", body)
	}
	got := onboarding(s)
	for _, step := range []string{events.OnboardingCode, events.OnboardingWork, events.OnboardingAgent, events.OnboardingConnected, events.OnboardingTaskTaken} {
		if !got[step] {
			t.Errorf("no onboarding_step %q recorded: %v", step, got)
		}
	}
	n := 0
	list, _ := s.Events.Pending()
	for _, e := range list {
		if e.Kind == events.OnboardingStep && e.Detail == events.OnboardingCode {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("onboarding_step code recorded %d times, want once", n)
	}
}

// The steps' done checks, one at a time, from the facts alone.
func TestFirstRunStepChecks(t *testing.T) {
	t.Parallel()

	s := &Server{Log: slog.New(slog.DiscardHandler), Now: time.Now}
	for _, c := range []struct {
		name string
		f    firstFacts
		now  string
		done []bool
	}{
		{"nothing", firstFacts{}, stepCode, []bool{false, false, false, false}},
		{"installed", firstFacts{repo: "acme/app"}, stepWork, []bool{true, false, false, false}},
		{"label", firstFacts{repo: "acme/app", labelOK: true}, stepAgent, []bool{true, true, false, false}},
		{"key made", firstFacts{repo: "acme/app", labelOK: true, added: true}, stepCheck, []bool{true, true, true, false}},
		{"agent asked without a key here", firstFacts{repo: "acme/app", labelOK: true, agent: "b1"}, stepCheck, []bool{true, true, true, false}},
		{"task taken", firstFacts{repo: "acme/app", labelOK: true, added: true, agent: "b1", took: "#3"}, "", []bool{true, true, true, true}},
		{"label missing, agent working", firstFacts{repo: "acme/app", added: true, agent: "b1"}, stepWork, []bool{true, false, true, false}},
	} {
		t.Run(c.name, func(t *testing.T) {
			fr := s.firstRunSteps(c.f)
			if fr.Open != c.now || fr.Done != (c.now == "") {
				t.Fatalf("open %q done %v, want %q", fr.Open, fr.Done, c.now)
			}
			nows := 0
			for i, st := range fr.Steps {
				if st.Done != c.done[i] {
					t.Errorf("step %d done %v, want %v", i+1, st.Done, c.done[i])
				}
				if st.Now {
					nows++
				}
				for j, l := range st.Links {
					if l.Primary && (!st.Now || j > 0) && st.ID != stepCheck {
						t.Errorf("step %d: only the step to do now has a filled button", i+1)
					}
				}
			}
			if nows > 1 {
				t.Fatalf("%d steps marked now", nows)
			}
		})
	}
}

// Step 3 is "Set up my team" for an admin on a server that keeps
// settings (#2411), and "Add an agent" for everyone else.
func TestFirstRunAgentStepSetsUpTheTeam(t *testing.T) {
	t.Parallel()

	f := firstFacts{repo: "acme/app", labelOK: true}
	for _, c := range []struct {
		name     string
		admin    bool
		settings bool
		text     string
		href     string
	}{
		{"admin", true, true, "Set up my team", "/r/acme/app/agents?team=set_up#team"},
		{"write access", false, true, "Add an agent", "/r/acme/app/agents"},
		{"no settings kept", true, false, "Add an agent", "/r/acme/app/agents"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := &Server{Log: slog.New(slog.DiscardHandler), Now: time.Now}
			if c.settings {
				s.Settings = &settings.Store{Base: config.Default()}
			}
			f := f
			f.canEdit = c.admin
			st := s.firstRunSteps(f).Steps[2]
			if !st.Now || len(st.Links) != 1 || st.Links[0].Text != c.text || st.Links[0].Href != c.href || !st.Links[0].Primary {
				t.Fatalf("%+v", st)
			}
		})
	}
}

// Step 4 waits for the label before offering a first task.
func TestFirstRunTaskWaitsForTheLabel(t *testing.T) {
	t.Parallel()

	s := &Server{Log: slog.New(slog.DiscardHandler), Now: time.Now}
	fr := s.firstRunSteps(firstFacts{repo: "acme/app", added: true, agent: "b1", labelOK: false,
		file: repoAlerts{Branch: "main"}, canEdit: true})
	st := fr.Steps[3]
	if fr.Task != nil || !strings.Contains(st.Text, "Merge the Mergepace settings change first") ||
		len(st.Links) != 1 || !strings.Contains(st.Links[0].Href, "/acme/app/new/main?") {
		t.Fatalf("%+v %+v", st, fr.Task)
	}
}

// Nothing is written while the file doesn't turn it on, or turns it off,
// or can't be read; a person without admin access is told to ask one.
func TestFirstRunLabelOnlyWhenTheFileSaysSo(t *testing.T) {
	t.Parallel()

	site, _, h, files, _ := firstApp(t)
	h.installed.Store(true)
	browser, _ := signIn(t, site, "good")
	for _, file := range []string{"", "tasks:\n  create_label: false\n", "tasks:\n  create_label: maybe\n", "alerts:\n  issue: true\n"} {
		files.set(file, file != "")
		pageOK(t, browser, site.URL+"/r/acme/app/setup")
	}
	if h.labels.Load() != 0 {
		t.Fatalf("%d labels made without tasks.create_label: true", h.labels.Load())
	}
	// The file exists: the editor opens, with the lines to copy.
	files.set("alerts:\n  issue: true\n", true)
	body := pageOK(t, browser, site.URL+"/r/acme/app/setup?change=create-label&why=retry")
	if !strings.Contains(body, `/acme/app/edit/main/.mergepace.yml"`) || !strings.Contains(body, "create_label: true") {
		t.Fatalf("an existing file\n%s", body)
	}

	h.perm.Store("write")
	site2, _, h2, _, _ := firstApp(t)
	h2.installed.Store(true)
	h2.perm.Store("write")
	b2, _ := signIn(t, site2, "good")
	body = pageOK(t, b2, site2.URL+"/r/acme/app/setup")
	if !strings.Contains(body, "Ask an admin of acme/app to do this step.") || strings.Contains(body, "/new/main?") {
		t.Fatalf("not an admin\n%s", body)
	}
}

// A push that changes .mergepace.yml makes the label; other pushes read
// nothing.
func TestFirstRunLabelAfterPush(t *testing.T) {
	t.Parallel()

	_, s, h, files, _ := firstApp(t)
	h.installed.Store(true)
	files.set(config.CreateLabelLines, true)
	s.labelAfterPush("acme/app", []webhookCommit{{Modified: []string{"README.md"}}})
	settleBackground(t, s)
	if h.labels.Load() != 0 {
		t.Fatal("a push that didn't touch .mergepace.yml made the label")
	}
	s.labelAfterPush("acme/app", []webhookCommit{{Added: []string{config.FileName}}})
	waitUntil(t, "the label after the push", func() bool { return h.labels.Load() != 0 })
	if h.labels.Load() != 1 {
		t.Fatalf("%d labels made after the push", h.labels.Load())
	}
}

// Waiting for the organization's owner: the page checks again, forgetting
// the list each time, and turns into the installed state.
func TestInstalledRequestTurnsIntoInstalled(t *testing.T) {
	t.Parallel()

	site, _, h, _, _ := firstApp(t)
	browser, _ := signIn(t, site, "good")
	body := pageOK(t, browser, site.URL+"/installed?setup_action=request&installation_id=7")
	if !strings.Contains(body, "Waiting for the organization&#39;s owner.") ||
		!strings.Contains(body, `hx-get="/start/part?waiting=1&amp;had="`) || !strings.Contains(body, `hx-trigger="every 30s"`) {
		t.Fatalf("waiting\n%s", body)
	}
	if body := pageOK(t, browser, site.URL+"/start/part?waiting=1&had="); !strings.Contains(body, "Waiting for the organization") {
		t.Fatalf("still waiting\n%s", body)
	}
	h.installed.Store(true)
	body = pageOK(t, browser, site.URL+"/start/part?waiting=1&had=")
	if !strings.Contains(body, "Mergepace is installed on acme/app.") || strings.Contains(body, "waiting=1") {
		t.Fatalf("accepted\n%s", body)
	}
}

// /installed trusts no installation_id: with nothing the person can see,
// or no setup_action, it goes home. It forgets only this person's list.
func TestInstalledShowsOnlyWhatThePersonSees(t *testing.T) {
	t.Parallel()

	site, _, h, _, _ := firstApp(t)
	a, _ := signIn(t, site, "good")
	b, _ := signIn(t, site, "good")
	pageOK(t, a, site.URL+"/")
	pageOK(t, b, site.URL+"/")
	for _, u := range []string{"/installed?setup_action=install&installation_id=99", "/installed?installation_id=7", "/installed?setup_action=update"} {
		code, _ := get(t, a, site.URL+u)
		resp, err := a.Get(site.URL + u)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if code != http.StatusSeeOther || resp.Header.Get("Location") != "/" {
			t.Fatalf("%s: %d %q", u, code, resp.Header.Get("Location"))
		}
	}
	h.installed.Store(true)
	pageOK(t, a, site.URL+"/installed?setup_action=install&installation_id=7")
	if body := pageOK(t, b, site.URL+"/"); !strings.Contains(body, "Welcome to Mergepace") {
		t.Fatalf("another session's list was forgotten too\n%s", body)
	}
	// #2768: /start sends people to the Setup tab.
	for _, tc := range []struct{ path, to string }{{"/start?repo=acme/app", "/r/acme/app/setup"}, {"/start", "/r/acme/app/setup"}} {
		resp, err := a.Get(site.URL + tc.path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != tc.to {
			t.Fatalf("%s: %d to %q, want 303 to %q", tc.path, resp.StatusCode, resp.Header.Get("Location"), tc.to)
		}
	}
	// A repository the person can't see is never shown.
	if code, _ := get(t, a, site.URL+"/start?repo=other/secret"); code != http.StatusSeeOther {
		t.Fatalf("/start for a repository the person can't see: %d", code)
	}
	if code, _ := get(t, a, site.URL+"/start/task?repo=other/secret"); code != http.StatusNotFound {
		t.Fatalf("/start/task for a repository the person can't see: %d", code)
	}
}

// With two or more repositories, /start (no ?repo=) opens the home page,
// and ?repo= still goes to that repository's Setup.
func TestStartWithManyRepositoriesOpensHome(t *testing.T) {
	t.Parallel()

	site, _, h, _, _ := firstApp(t)
	h.installed.Store(true)
	h.second.Store(true)
	c, _ := signIn(t, site, "good")
	for _, tc := range []struct{ path, to string }{{"/start", "/"}, {"/start?repo=acme/two", "/r/acme/two/setup"}} {
		resp, err := c.Get(site.URL + tc.path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != tc.to {
			t.Fatalf("%s: %d to %q, want 303 to %q", tc.path, resp.StatusCode, resp.Header.Get("Location"), tc.to)
		}
	}
}

// "Write a first task" opens the new-issue page with the label and a
// Paths: line; a folder that isn't the repository's is refused.
func TestFirstRunWriteTask(t *testing.T) {
	t.Parallel()

	site, _, h, _, _ := firstApp(t)
	h.installed.Store(true)
	browser, _ := signIn(t, site, "good")
	resp, err := browser.Get(site.URL + "/start/task?repo=acme/app&folder=")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	loc, _ := url.Parse(resp.Header.Get("Location"))
	if resp.StatusCode != http.StatusSeeOther || loc.Path != "/acme/app/issues/new" ||
		loc.Query().Get("labels") != "agent-ready" || !strings.Contains(loc.Query().Get("body"), "Paths: **") {
		t.Fatalf("%d %s", resp.StatusCode, loc)
	}
	if code, _ := get(t, browser, site.URL+"/start/task?repo=acme/app&folder=../x"); code != http.StatusBadRequest {
		t.Fatalf("a folder not in the repository: %d", code)
	}
}

// Overview, Agents and Setup point to the next step until the first run
// is done.
func TestFirstRunEmptyStatesPointToTheNextStep(t *testing.T) {
	t.Parallel()

	site, s, h, _, setup := firstApp(t)
	h.installed.Store(true)
	browser, _ := signIn(t, site, "good")
	for _, p := range []string{"/r/acme/app/today", "/r/acme/app/team", "/r/acme/app/setup"} {
		body := pageOK(t, browser, site.URL+p)
		if p == "/r/acme/app/setup" {
			continue // the step with its button: TestFirstRunSetupShowsTheStepsButton
		}
		if !strings.Contains(body, `Get started, step 2 of 4: <a href="/r/acme/app/setup#step-work">Where&#39;s the work?</a>`) {
			t.Fatalf("%s\n%s", p, body)
		}
	}
	setup.set(labelThereRow)
	s.Events.Add(events.Event{Repo: "acme/app", Kind: events.ClaimGranted, Agent: "octo/b1", Task: "#3"})
	for _, p := range []string{"/r/acme/app/today", "/r/acme/app/team", "/r/acme/app/setup"} {
		if body := pageOK(t, browser, site.URL+p); strings.Contains(body, "Get started, step") {
			t.Fatalf("%s once done\n%s", p, body)
		}
	}
}

// The waiting check refuses a wrong link, and with no repository at all it
// keeps waiting rather than failing.
func TestInstalledWaitingCheckLinks(t *testing.T) {
	t.Parallel()

	site, _, _, _, _ := firstApp(t)
	browser, _ := signIn(t, site, "good")
	for _, q := range []string{"have=-1", "had=zz", "had=0123456789", "", "have=x"} {
		if code, body := get(t, browser, site.URL+"/start/part?waiting=1&"+q); code != http.StatusBadRequest {
			t.Fatalf("%q: %d\n%s", q, code, body)
		}
	}
	for _, q := range []string{"have=0", "had=", "had=0badf00d"} {
		if body := pageOK(t, browser, site.URL+"/start/part?waiting=1&"+q); !strings.Contains(body, "Waiting for the organization") {
			t.Fatalf("%q\n%s", q, body)
		}
	}
}

// /installed names the repository just installed, not an older one whose
// first run isn't done; an installation that adds nothing the person can
// see goes home. The waiting check compares names, not counts.
func TestInstalledNamesTheNewRepository(t *testing.T) {
	t.Parallel()

	site, _, h, _, _ := firstApp(t)
	h.installed.Store(true)
	browser, _ := signIn(t, site, "good")
	pageOK(t, browser, site.URL+"/") // the person sees acme/app, its first run not done

	// Someone else's installation: nothing new.
	resp, err := browser.Get(site.URL + "/installed?setup_action=install&installation_id=99")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/" {
		t.Fatalf("an installation adding nothing: %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}

	// Waiting with acme/app known: still waiting while nothing is new.
	had := "had=" + repoMark("acme/app")
	if body := pageOK(t, browser, site.URL+"/start/part?waiting=1&"+had); !strings.Contains(body, "Waiting for the organization") {
		t.Fatalf("nothing new yet\n%s", body)
	}

	h.second.Store(true)
	body := pageOK(t, browser, site.URL+"/installed?setup_action=install&installation_id=7")
	if !strings.Contains(body, "Mergepace is installed on acme/two.") || strings.Contains(body, "installed on acme/app") {
		t.Fatalf("the new repository should be named\n%s", body)
	}
	body = pageOK(t, browser, site.URL+"/start/part?waiting=1&"+had)
	if !strings.Contains(body, "Mergepace is installed on acme/two.") {
		t.Fatalf("the waiting check should name the new repository\n%s", body)
	}
}

// #3639: a kept list (even with its refresh held) never hides the repository
// that was just installed: the install page reads the list as GitHub gives it.
func TestInstalledIgnoresKeptRepoList(t *testing.T) {
	t.Parallel()

	site, app, h, _, _ := firstApp(t)
	h.installed.Store(true)
	browser, _ := signIn(t, site, "good")
	pageOK(t, browser, site.URL+"/")
	app.frameAfterFn = firedAfter
	app.mu.Lock()
	for _, e := range app.repoLists {
		e.repos, e.at, e.reading = []string{"acme/app"}, app.Now(), make(chan struct{})
	}
	app.mu.Unlock()

	h.second.Store(true)
	body := pageOK(t, browser, site.URL+"/installed?setup_action=install&installation_id=7")
	if !strings.Contains(body, "Mergepace is installed on acme/two.") {
		t.Fatalf("the new repository should be named although a list was kept\n%s", body)
	}
}

// goesHome gets u and fails unless it redirects to the home page.
func goesHome(t *testing.T, c *http.Client, u string) {
	t.Helper()
	resp, err := c.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/" {
		t.Fatalf("%s: %d %q, want a redirect home", u, resp.StatusCode, resp.Header.Get("Location"))
	}
}

// A session that never read the person's list (GitHub's Setup URL sends
// them through sign-in, so a fresh one) has nothing to compare with: the
// new repository comes from the installation's own list, read with the
// person's token, and an installation they can't open goes home.
func TestInstalledFreshSession(t *testing.T) {
	t.Parallel()

	site, _, h, _, _ := firstApp(t)
	h.installed.Store(true)
	browser, _ := signIn(t, site, "good") // straight to /installed, / never opened
	goesHome(t, browser, site.URL+"/installed?setup_action=install&installation_id=99")
	fresh, _ := signIn(t, site, "good")
	body := pageOK(t, fresh, site.URL+"/installed?setup_action=install&installation_id=7")
	if !strings.Contains(body, "Mergepace is installed on acme/app.") {
		t.Fatalf("the installation's repository should be named\n%s", body)
	}
}

// A list over the cap isn't kept, so it isn't compared with: someone
// else's installation still goes home, not "installed on" an old one.
func TestInstalledListOverTheCap(t *testing.T) {
	t.Parallel()

	site, _, h, _, _ := firstApp(t)
	h.installed.Store(true)
	h.many.Store(true)
	browser, _ := signIn(t, site, "good")
	pageOK(t, browser, site.URL+"/") // 251 repositories listed
	goesHome(t, browser, site.URL+"/installed?setup_action=install&installation_id=99")
	pageOK(t, browser, site.URL+"/")
	if body := pageOK(t, browser, site.URL+"/installed?setup_action=install&installation_id=7"); !strings.Contains(body, "Mergepace is installed on acme/app.") {
		t.Fatalf("installation 7's first repository should be named\n%s", body)
	}
}

// Without the GitHub App (a token instead) there is nothing to install:
// no first run anywhere, and its pages go home.
func TestFirstRunOffWithoutTheApp(t *testing.T) {
	t.Parallel()

	site, s, h, _, _ := firstApp(t)
	h.installed.Store(true)
	browser, _ := signIn(t, site, "good")
	s.App = nil
	for _, p := range []string{"/r/acme/app/today", "/r/acme/app/team", "/r/acme/app/setup", "/"} {
		if code, body := get(t, browser, site.URL+p); strings.Contains(body, "Get started") {
			t.Fatalf("%s (%d) shows the first run\n%s", p, code, body)
		}
	}
	goesHome(t, browser, site.URL+"/start?repo=acme/app")
	goesHome(t, browser, site.URL+"/installed?setup_action=install&installation_id=7")
}

// Step 2 is done once an agent took a task, however the work was found
// (another task source, or Setup's row not read).
func TestFirstRunWorkDoneOnceATaskWasTaken(t *testing.T) {
	t.Parallel()

	site, s, h, _, setup := firstApp(t)
	h.installed.Store(true)
	setup.set(setupcheck.Row{Key: setupcheck.KeyTaskLabel, State: setupcheck.Unknown})
	browser, _ := signIn(t, site, "good")
	s.Events.Add(events.Event{Repo: "acme/app", Kind: events.ClaimGranted, Agent: "octo/b1", Task: "#3"})
	for _, p := range []string{"/r/acme/app/today", "/r/acme/app/team", "/r/acme/app/setup"} {
		if body := pageOK(t, browser, site.URL+p); strings.Contains(body, "Get started, step") {
			t.Fatalf("%s: a task was taken, so the first run is done\n%s", p, body)
		}
	}
}

// While the first run shows, its step holds the page's one filled button
// and nothing is typed: the "Open a repository" field is hidden.
func TestFirstRunOneFilledButton(t *testing.T) {
	t.Parallel()

	site, _, h, _, _ := firstApp(t)
	browser, _ := signIn(t, site, "good")
	check := func(u string) {
		t.Helper()
		body := pageOK(t, browser, u)
		if !strings.Contains(body, `id="first-run"`) {
			t.Fatalf("%s: no first run\n%s", u, body)
		}
		if n := strings.Count(body, "button primary") + strings.Count(body, `class="primary"`); n != 1 || strings.Contains(body, `id="open-repo"`) {
			t.Fatalf("%s: %d filled buttons (want 1), or the typed field shows\n%s", u, n, body)
		}
	}
	check(site.URL + "/")
	h.installed.Store(true)
	check(site.URL + "/installed?setup_action=install&installation_id=7")
	check(site.URL + "/")
	check(site.URL + "/r/acme/app/setup")
}

// A .mergepace.yml with a tasks: section gets one line under it, never a
// second tasks: section; a file that can't be read says so.
func TestFirstRunSettingsChangeKeepsTheFileReadable(t *testing.T) {
	t.Parallel()

	site, _, h, files, _ := firstApp(t)
	h.installed.Store(true)
	browser, _ := signIn(t, site, "good")
	files.set("tasks:\n  label: agent-ready\n", true)
	body := pageOK(t, browser, site.URL+"/r/acme/app/setup?change=create-label&why=retry")
	if !strings.Contains(body, "add this line under tasks:, then commit:") ||
		!strings.Contains(body, ">  create_label: true\n</textarea>") || strings.Contains(body, ">tasks:") {
		t.Fatalf("a file with tasks:\n%s", body)
	}
	files.set("tasks:\n  label: a\ntasks:\n  focus: [b]\n", true)
	body = pageOK(t, browser, site.URL+"/r/acme/app/setup")
	if !strings.Contains(body, "Mergepace can&#39;t read .mergepace.yml on main") ||
		!strings.Contains(body, `/acme/app/edit/main/.mergepace.yml"`) || strings.Contains(body, "<textarea") {
		t.Fatalf("a file that can't be read\n%s", body)
	}
	if h.labels.Load() != 0 {
		t.Fatal("a label was made")
	}
}

// Steps that were done stay done when the events behind them are gone (a
// restart): an access key that works still counts as an agent added, and
// a first run seen done stays done on this server copy.
func TestFirstRunStepsStayDone(t *testing.T) {
	t.Parallel()

	site, s, h, _, setup := firstApp(t)
	h.installed.Store(true)
	setup.set(labelThereRow)
	browser, _ := signIn(t, site, "good")
	_, c, _ := s.Tokens.Make("acme/app", "octo", time.Now())
	if err := s.Issued.Add(c, time.Now()); err != nil { // saved, as making a key on the Agents tab does
		t.Fatal(err)
	}
	s.Events = &events.Log{} // a restart: no events
	if body := pageOK(t, browser, site.URL+"/r/acme/app/setup"); stepNow(t, body) != stepCheck {
		t.Fatalf("a saved key should count as step 3 done\n%s", body)
	}

	s.Events.Add(events.Event{Repo: "acme/app", Kind: events.ClaimGranted, Agent: "octo/b1", Task: "#3"})
	if body := pageOK(t, browser, site.URL+"/r/acme/app/setup"); !strings.Contains(body, "Every step is done.") {
		t.Fatalf("done\n%s", body)
	}
	s.Events = &events.Log{}
	setup.set(labelMissingRow)
	for _, p := range []string{"/r/acme/app/setup", "/r/acme/app/today"} {
		body := pageOK(t, browser, site.URL+p)
		if strings.Contains(body, "Get started, step") || (p == "/r/acme/app/setup" && !strings.Contains(body, "Every step is done.")) {
			t.Fatalf("%s: a first run seen done came back\n%s", p, body)
		}
	}
}

// After a restart the claim behind step 4 may be gone from memory; the
// saved log (RepoClaimed) still counts it, and an error there counts as
// not known (the step stays open).
func TestFirstRunTaskTakenFromTheSavedLog(t *testing.T) {
	t.Parallel()

	site, s, h, _, setup := firstApp(t)
	h.installed.Store(true)
	setup.set(labelThereRow)
	browser, _ := signIn(t, site, "good")
	s.Events.Add(events.Event{Repo: "acme/app", Kind: events.WorkerKeyMade, Agent: "octo", Detail: "builder"})
	s.RepoClaimed = func(context.Context, string) (bool, error) { return false, errors.New("database not available") }
	if body := pageOK(t, browser, site.URL+"/r/acme/app/setup"); stepNow(t, body) != stepCheck {
		t.Fatalf("not known: step 4 stays open\n%s", body)
	}
	var asked atomic.Value
	s.RepoClaimed = func(_ context.Context, repo string) (bool, error) { asked.Store(repo); return true, nil }
	body := pageOK(t, browser, site.URL+"/r/acme/app/setup")
	if !strings.Contains(body, "Every step is done.") || !strings.Contains(body, "An agent took a first task.") || asked.Load() != "acme/app" {
		t.Fatalf("a saved claim: asked %v\n%s", asked.Load(), body)
	}
}

// The Setup tab shows the first run's next step with the same button as
// the first run, as the page's one filled button: the settings change on
// step 2, Add an agent on step 3, the "Write a first task" picker on
// step 4.
func TestFirstRunSetupShowsTheStepsButton(t *testing.T) {
	t.Parallel()

	site, s, h, _, setup := firstApp(t)
	h.installed.Store(true)
	browser, _ := signIn(t, site, "good")
	filled := func(body string) int {
		return strings.Count(body, "button primary") + strings.Count(body, `class="primary"`)
	}
	check := func(step string, want ...string) {
		t.Helper()
		body := pageOK(t, browser, site.URL+"/r/acme/app/setup")
		for _, w := range want {
			if !strings.Contains(body, w) {
				t.Fatalf("%s: no %q\n%s", step, w, body)
			}
		}
		if n := filled(body); n != 1 {
			t.Fatalf("%s: %d filled buttons, want 1\n%s", step, n, body)
		}
	}
	check("step 2", `id="step-work" aria-current="step"`,
		`/acme/app/settings-change?change=create-label`, `<button type="submit" class="primary">Open the pull request</button>`)

	setup.set(labelThereRow)
	check("step 3", `id="step-agent" aria-current="step"`, `<a class="button primary" href="/r/acme/app/agents">Add an agent</a>`)

	s.Events.Add(events.Event{Repo: "acme/app", Kind: events.WorkerKeyMade, Agent: "octo", Detail: "builder"})
	s.Events.Add(events.Event{Repo: "acme/app", Kind: events.ClaimReleased, Agent: "octo/builder-1", Task: "x"})
	check("step 4", `id="step-check" aria-current="step"`, `action="/start/task"`,
		`<input type="hidden" name="repo" value="acme/app">`, `<button type="submit" class="primary">Write a first task ↗</button>`)
}

// first_merge is recorded when an agent's pull request merges, once per
// repository, with the merge's time, even though the first run was done
// (a task taken) long before.
func TestFirstRunFirstMergeRecorded(t *testing.T) {
	t.Parallel()

	site, s, h, _, setup := firstApp(t)
	h.installed.Store(true)
	setup.set(labelThereRow)
	browser, _ := signIn(t, site, "good")
	s.Events.Add(events.Event{Repo: "acme/app", Kind: events.WorkerKeyMade, Agent: "octo", Detail: "builder"})
	s.Events.Add(events.Event{Repo: "acme/app", Kind: events.ClaimGranted, Agent: "octo/builder-1", Task: "#12"})
	if body := pageOK(t, browser, site.URL+"/r/acme/app/setup"); !strings.Contains(body, "Every step is done.") {
		t.Fatalf("not done\n%s", body)
	}
	if onboarding(s)[events.OnboardingFirstMerge] {
		t.Fatal("first_merge before any merge")
	}
	merge := func(n int, by string) {
		pr := &webhookPR{Number: n, Merged: true}
		pr.User.Login = by
		pr.Head.Ref = "fix-" + strconv.Itoa(n)
		pr.Head.Repo, pr.Base.Repo = &github.Repo{FullName: "acme/app"}, &github.Repo{FullName: "acme/app"}
		s.recordEvents("pull_request", "closed", "acme/app", "main", pr, nil, nil)
	}
	merge(11, "octo") // a person's pull request: not an agent's first merge
	if onboarding(s)[events.OnboardingFirstMerge] {
		t.Fatal("first_merge for a person's pull request")
	}
	merge(13, "builder[bot]") // an agent's
	merge(14, "builder[bot]")
	pageOK(t, browser, site.URL+"/r/acme/app/setup")
	list, _ := s.Events.Pending()
	var firsts []events.Event
	var mergedAt time.Time
	for _, e := range list {
		switch {
		case e.Kind == events.OnboardingStep && e.Detail == events.OnboardingFirstMerge:
			firsts = append(firsts, e)
		case e.Kind == events.PRMerged && e.PR == 13:
			mergedAt = e.At
		}
	}
	if len(firsts) != 1 || mergedAt.IsZero() || !firsts[0].At.Equal(mergedAt) {
		t.Fatalf("first_merge %v, want once at the merge's time %v", firsts, mergedAt)
	}
}

// A merge recorded while the repository's settings can't be read has no
// agent or person mark: it may be a person's, so it is no first merge.
func TestFirstRunFirstMergeNotWhileSettingsUnread(t *testing.T) {
	t.Parallel()

	app, h := idApp(t, func(st *settings.Settings) { st.AgentBranchPrefixes = []string{"bot/"} })
	merge := func(n int) {
		pr := &webhookPR{Number: n, Merged: true}
		pr.User.Login = "builder[bot]"
		pr.Head.Ref = "bot/x" + strconv.Itoa(n)
		pr.Head.Repo, pr.Base.Repo = &github.Repo{FullName: "acme/app"}, &github.Repo{FullName: "acme/app"}
		app.recordEvents("pull_request", "closed", "acme/app", "main", pr, nil, nil)
	}
	h.set("acme/app", "")
	merge(1)
	if onboarding(app)[events.OnboardingFirstMerge] {
		t.Fatal("first_merge for a merge recorded while the settings couldn't be read")
	}
	var f firstFacts
	f.readEvents(app.Events.Recent("acme/app", 20))
	if !f.merged.IsZero() {
		t.Fatal("an unmarked merge counted as the first merge")
	}
	h.set("acme/app", "42")
	merge(2)
	if !onboarding(app)[events.OnboardingFirstMerge] {
		t.Fatal("no first_merge for an agent's merge once the settings read")
	}
}

// While step 2 is open, page views share one read of the default branch's
// head for firstRunHeadFresh; after it, the next view reads it again.
func TestFirstRunHeadReadShared(t *testing.T) {
	t.Parallel()

	_, s, h, files, _ := firstApp(t)
	h.installed.Store(true)
	now := time.Now()
	s.Now = func() time.Time { return now }
	ctx := context.Background()
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	for range 5 {
		if f := s.firstRunFacts(ctx, r, "acme/app"); f.labelOK {
			t.Fatal("the label counts as there")
		}
	}
	if n := files.headReads(); n != 1 {
		t.Fatalf("5 views read the head %d times, want 1", n)
	}
	now = now.Add(firstRunHeadFresh)
	s.firstRunFacts(ctx, r, "acme/app")
	if n := files.headReads(); n != 2 {
		t.Fatalf("after firstRunHeadFresh: %d head reads, want 2", n)
	}
	if firstRunHeadFresh >= firstRunPollWork {
		t.Fatal("the head is kept past the page's next check")
	}
}

// A push that changes .mergepace.yml drops the head kept for the
// repository, so the label is made at once, not after firstRunHeadFresh.
func TestFirstRunLabelAfterPushDropsTheKeptHead(t *testing.T) {
	_, s, h, files, _ := firstApp(t)
	h.installed.Store(true)
	files.changed = nil // the clock stands still: only the push drops the kept head
	ctx := context.Background()
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	if f := s.firstRunFacts(ctx, r, "acme/app"); f.labelOK {
		t.Fatal("the label counts as there")
	}
	files.set(config.CreateLabelLines, true)
	s.labelAfterPush("acme/app", []webhookCommit{{Modified: []string{config.FileName}}})
	waitUntil(t, "the label after the push", func() bool { return h.labels.Load() != 0 })
	if h.labels.Load() != 1 {
		t.Fatalf("%d labels made after the push", h.labels.Load())
	}
	// The label's POST is counted before the server notes it as made, so
	// wait for the page's own state, not only the count.
	waitUntil(t, "step 2 to close after the push made the label", func() bool { return s.firstRunFacts(ctx, r, "acme/app").labelOK })
}

// While step 2 is open, what the code host allows (the labels permission)
// is read once, not on every view.
func TestFirstRunLabelsPermissionReadOnce(t *testing.T) {
	t.Parallel()

	site, _, h, _, _ := firstApp(t)
	h.installed.Store(true)
	h.noIssues.Store(true)
	browser, _ := signIn(t, site, "good")
	body := pageOK(t, browser, site.URL+"/r/acme/app/setup")
	if stepNow(t, body) != stepWork || !strings.Contains(body, "then New label") {
		t.Fatalf("step 2 should say how to make the label by hand\n%s", body)
	}
	apps, lookups := h.apps.Load(), h.lookups.Load()
	for range 3 {
		pageOK(t, browser, site.URL+"/r/acme/app/setup")
	}
	if h.apps.Load() != apps || h.lookups.Load() != lookups {
		t.Fatalf("3 more views read the App %d and the installation %d more times, want 0",
			h.apps.Load()-apps, h.lookups.Load()-lookups)
	}
}

// firstNotes is firstSetup with notes kept by a Setup checker on a shared
// database (SetupNotes).
type firstNotes struct {
	*firstSetup
	r *setupcheck.Runner
}

func (f firstNotes) Note(ctx context.Context, repo string, n setupcheck.Noted) {
	f.r.Note(ctx, repo, n)
}
func (f firstNotes) Noted(repo string) setupcheck.Noted { return f.r.Noted(repo) }

// A first run seen done is noted where every server copy reads it
// (#1297), once, so it never shows again after a restart, once the events
// behind it are gone.
func TestFirstRunDoneKeptAfterRestart(t *testing.T) {
	t.Parallel()

	site, s, h, _, setup := firstApp(t)
	h.installed.Store(true)
	setup.set(labelThereRow)
	db := &notedSaved{}
	s.Setup = firstNotes{setup, &setupcheck.Runner{Saved: db}}
	browser, _ := signIn(t, site, "good")
	s.Events.Add(events.Event{Repo: "acme/app", Kind: events.WorkerKeyMade, Agent: "octo", Detail: "builder"})
	s.Events.Add(events.Event{Repo: "acme/app", Kind: events.ClaimGranted, Agent: "octo/b1", Task: "#3"})
	for range 2 {
		if body := pageOK(t, browser, site.URL+"/r/acme/app/setup"); !strings.Contains(body, "Every step is done.") {
			t.Fatalf("done\n%s", body)
		}
	}
	if db.saves != 1 || db.noted("acme/app").FirstRunDone.IsZero() {
		t.Fatalf("first run done: %d saves, noted %+v", db.saves, db.noted("acme/app"))
	}
	// A restart: nothing in memory, no events, the label gone.
	s.firstLabels.mu.Lock()
	s.firstLabels.finished = nil
	s.firstLabels.mu.Unlock()
	s.Events = &events.Log{}
	setup.set(labelMissingRow)
	s.Setup = firstNotes{setup, &setupcheck.Runner{Saved: db}}
	for _, p := range []string{"/r/acme/app/setup", "/r/acme/app/today"} {
		body := pageOK(t, browser, site.URL+p)
		if strings.Contains(body, "Get started, step") || (p == "/r/acme/app/setup" && !strings.Contains(body, "Every step is done.")) {
			t.Fatalf("%s: a first run done came back after a restart\n%s", p, body)
		}
	}
}

// #2337: on an Enterprise server the first-run links (labels, and the
// .mergepace.yml editor) point at the configured host.
func TestFirstRunLinksOnEnterprise(t *testing.T) {
	t.Parallel()

	s := &Server{Log: slog.New(slog.DiscardHandler), Now: time.Now, App: ghapp.New(1, nil, "https://ghe.example.com/api/v3")}
	work := func(f firstFacts) firstStep {
		f.repo, f.added, f.agent, f.canEdit = "acme/app", true, "b1", true
		return s.firstRunSteps(f).Steps[1]
	}
	st := work(firstFacts{labels: codehost.Trip{Cannot: []codehost.Need{codehost.Labels}}})
	if len(st.Links) != 1 || st.Links[0].Href != "https://ghe.example.com/acme/app/labels" {
		t.Errorf("labels link: %+v", st.Links)
	}
	for name, file := range map[string]repoAlerts{
		"exists":        {Branch: "release/1", Exists: true},
		"can't be read": {Branch: "release/1", Exists: true, Broken: true},
	} {
		st := work(firstFacts{file: file, why: changeFailed})
		if len(st.Links) == 0 || st.Links[len(st.Links)-1].Href != "https://ghe.example.com/acme/app/edit/release/1/.mergepace.yml" {
			t.Errorf("%s: %+v", name, st.Links)
		}
	}
}

// #2353: the new-file and new-issue links come from the code host's
// adapter, on the host's own address (an Enterprise server too).
func TestNewFileAndIssueLinksOnEnterprise(t *testing.T) {
	t.Parallel()

	web := "https://ghe.example.com"
	if got := newFileLink(web, "acme/app", "main", ".mergepace.yml", "a b"); got != web+"/acme/app/new/main?filename=.mergepace.yml&value=a+b" {
		t.Errorf("new file: %q", got)
	}
	if got := newIssueLink(web, "acme/app", "Paths: **", []string{"agent-ready"}); got != web+"/acme/app/issues/new?body=Paths%3A+%2A%2A&labels=agent-ready" {
		t.Errorf("new issue: %q", got)
	}
	// Nothing to link to without a branch: the repository's own page.
	if got := newFileLink(web, "acme/app", "", ".mergepace.yml", "a"); got != web+"/acme/app" {
		t.Errorf("no branch: %q", got)
	}
}

// #2367: the first run reads the task label row by its Problem name: a
// label there on no issue yet is there (step 2 done, nothing offered to
// create it), and one whose existence couldn't be read is not there, so
// the settings change creates it. Rows saved before the names are read as
// before.
func TestFirstRunTaskLabelByProblemName(t *testing.T) {
	t.Parallel()

	row := func(problem, label, detail string) setupcheck.Row {
		return setupcheck.Row{Key: setupcheck.KeyTaskLabel, State: setupcheck.Problem, Problem: problem, Label: label, Detail: detail}
	}
	for _, c := range []struct {
		name  string
		row   setupcheck.Row
		there bool
	}{
		{"there, no issues", row(setupcheck.ProblemNoLabelledIssues, "agent-ready", "Add it to the issues agents may work on."), true},
		{"missing", labelMissingRow, false},
		{"not known", row(setupcheck.ProblemTaskLabelNotKnown, "agent-ready", "Mergepace couldn't check whether the label exists."), false},
		{"unknown", setupcheck.Row{Key: setupcheck.KeyTaskLabel, State: setupcheck.Unknown, Label: "agent-ready"}, false},
		{"saved before: there, no issues", row(setupcheck.ProblemNoTaskLabel, "", "Add it to the issues agents may work on."), true},
		{"saved before: missing", row(setupcheck.ProblemNoTaskLabel, "", "Mergepace can create the label; then add it."), false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			site, _, h, files, setup := firstApp(t)
			h.installed.Store(true)
			setup.set(c.row)
			browser, _ := signIn(t, site, "good")
			body := pageOK(t, browser, site.URL+"/r/acme/app/setup")
			if got := stepNow(t, body) != stepWork; got != c.there {
				t.Fatalf("step 2 done %v, want %v (step %q)\n%s", got, c.there, stepNow(t, body), body)
			}
			// The settings change lands: the label is created only when
			// it isn't known to be there.
			files.set(config.CreateLabelLines, true)
			pageOK(t, browser, site.URL+"/r/acme/app/setup")
			if made := h.labels.Load() == 1; made == c.there {
				t.Fatalf("label made %d times; there %v", h.labels.Load(), c.there)
			}
		})
	}
}

// slowCache is a firstSlow whose reads a test controls: each read waits on
// release (when set) and is counted; waits end when the test fires `fire`.
func slowCache(reads *atomic.Int32, release chan struct{}, started chan struct{}) (*firstSlow, chan time.Time, *Server) {
	fire := make(chan time.Time, 1)
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	s := &Server{Now: func() time.Time { return now }}
	c := &firstSlow{
		after: func(time.Duration) <-chan time.Time { return fire },
		read: func(ctx context.Context, repo string, want firstWant) firstSlowFacts {
			n := reads.Add(1)
			if started != nil {
				started <- struct{}{}
			}
			if release != nil {
				<-release
			}
			return firstSlowFacts{folders: []string{fmt.Sprintf("read-%d", n)}}
		},
	}
	return c, fire, s
}

// A code host that stalls doesn't stall the page: after the short wait it
// gets the last known facts (none the first time), and the answer shows once
// the read ends.
func TestFirstSlowAnswersAtOnceWhileTheCodeHostStalls(t *testing.T) {
	t.Parallel()
	var reads atomic.Int32
	release := make(chan struct{})
	c, fire, s := slowCache(&reads, release, nil)
	fire <- time.Time{} // the wait is over at once (a fake clock)
	got := c.get(context.Background(), s, "acme/app", firstWant{folders: true}, time.Time{})
	if got.folders != nil {
		t.Fatalf("first load with nothing kept: %v, want no facts", got.folders)
	}
	release <- struct{}{}
	got = c.get(context.Background(), s, "acme/app", firstWant{folders: true}, time.Time{}) // waits for the read
	if len(got.folders) != 1 || got.folders[0] != "read-1" {
		t.Fatalf("after the read ended: %v", got.folders)
	}
	// Stale facts: the page gets the last known ones while one read runs.
	s.Now = func() time.Time { return time.Date(2026, 11, 20, 12, 5, 0, 0, time.UTC) }
	fire <- time.Time{}
	got = c.get(context.Background(), s, "acme/app", firstWant{folders: true}, time.Time{})
	if len(got.folders) != 1 || got.folders[0] != "read-1" {
		t.Fatalf("stale facts while a read stalls: %v, want the last known read-1", got.folders)
	}
	release <- struct{}{}
}

// Facts are kept per repository, one read at a time each, and a step done
// on Setup (its checks run again, or a reset) is read again.
func TestFirstSlowOneReadAtATimeAndResets(t *testing.T) {
	t.Parallel()
	var reads atomic.Int32
	release := make(chan struct{})
	started := make(chan struct{}, 10)
	c, fire, s := slowCache(&reads, release, started)
	var wg sync.WaitGroup
	for range 5 { // five page loads at once, all waiting at most the short wait
		fire <- time.Time{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.get(context.Background(), s, "acme/app", firstWant{}, time.Time{})
		}()
		wg.Wait()
	}
	<-started
	if n := reads.Load(); n != 1 {
		t.Fatalf("%d reads for five loads while one runs, want 1", n)
	}
	release <- struct{}{}
	c.get(context.Background(), s, "acme/app", firstWant{}, time.Time{})
	c.get(context.Background(), s, "acme/app", firstWant{}, time.Time{})
	if n := reads.Load(); n != 1 {
		t.Fatalf("%d reads after the facts were kept, want 1", n)
	}
	// load asks for repo's facts, waits for the read it starts, and lets it end.
	load := func(repo string, checked time.Time) firstSlowFacts {
		out := make(chan firstSlowFacts, 1)
		go func() { out <- c.get(context.Background(), s, repo, firstWant{}, checked) }()
		<-started
		release <- struct{}{}
		return <-out
	}
	// Another repository has its own.
	load("acme/other", time.Time{})
	if n := reads.Load(); n != 2 {
		t.Fatalf("%d reads with a second repository, want 2", n)
	}
	// Setup's checks ran again (a button there): read again.
	got := load("acme/app", time.Now())
	if n := reads.Load(); n != 3 || len(got.folders) != 1 || got.folders[0] != "read-3" {
		t.Fatalf("after Setup's checks ran again: %d reads, %v", n, got.folders)
	}
	// A reset drops them.
	c.reset("acme/app")
	load("ACME/app", time.Now())
	if n := reads.Load(); n != 4 {
		t.Fatalf("after a reset: %d reads, want 4", n)
	}
}

// The repositories kept are bounded.
func TestFirstSlowKeepsFewRepositories(t *testing.T) {
	t.Parallel()
	var reads atomic.Int32
	c, _, s := slowCache(&reads, nil, nil)
	for i := 0; i < firstSlowMax+50; i++ {
		c.get(context.Background(), s, fmt.Sprintf("acme/app-%d", i), firstWant{}, time.Time{})
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.by) > firstSlowMax {
		t.Fatalf("%d repositories kept, want at most %d", len(c.by), firstSlowMax)
	}
}

// The "Where's the work?" step links to the guide's part that says how to
// check setup and the label (part 3), which exists in the guide.
func TestFirstRunWorkStepLinksToCheckSetup(t *testing.T) {
	t.Parallel()

	if got := firstRunGuide[stepWork]; got != "/docs/getting-started#3-check-setup" {
		t.Fatalf("the work step links to %q", got)
	}
	guide, err := os.ReadFile("../../docs/guide/getting-started.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(guide), "\n## 3. Check setup\n") {
		t.Fatal("the guide has no part 3, Check setup")
	}
}

// #3536: the Setup tab's "Get started: every step is done" fold shows only
// when no Setup step is left, the same count the headline and the other
// pages give: a first run seen done doesn't hide a step still to do.
func TestSetupDoneFoldFollowsStepsLeft(t *testing.T) {
	t.Parallel()

	tests := row(setupcheck.KeyTests, setupcheck.Problem, "Run your tests on pull requests")
	tests.Problem = "no_tests"
	for _, c := range []struct {
		name string
		rows []setupcheck.Row
		fold bool
	}{
		{"nothing left", []setupcheck.Row{row(setupcheck.KeyInstalled, setupcheck.Done, "Mergepace is installed")}, true},
		{"a step left", []setupcheck.Row{row(setupcheck.KeyInstalled, setupcheck.Done, "Mergepace is installed"), tests}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			site, app := connectorApp(t, "admin")
			app.Setup = &fakeSetup{ok: true, checked: setupChecked, rows: c.rows}
			app.firstLabels.noteDone("acme/app")
			browser, _ := signIn(t, site, "good")
			code, body := get(t, browser, site.URL+"/r/acme/app/setup")
			if code != http.StatusOK {
				t.Fatalf("got %d\n%s", code, body)
			}
			if got := strings.Contains(body, "Get started: every step is done"); got != c.fold {
				t.Fatalf("fold shown %v, want %v\n%s", got, c.fold, body)
			}
		})
	}
}

func TestSetupCheckStepShowsPlainAgentNames(t *testing.T) {
	t.Parallel()
	var s Server
	st := firstStep{Done: true}
	s.checkStep(&st, &firstRun{}, firstFacts{agent: "octo-owner/reviewer-a-s-c5c0a44389", tookBy: "octo-owner/reviewer-a-s-c5c0a44389", took: "#7", repo: "acme/app"}, "")
	if !strings.Contains(st.Text, "octo-owner/reviewer-a took #7.") || strings.Contains(st.Text, "-s-c5c0") {
		t.Errorf("text = %q", st.Text)
	}
	st = firstStep{Now: true}
	s.checkStep(&st, &firstRun{}, firstFacts{agent: "octo-owner/reviewer-a-s-c5c0a44389", repo: "acme/app"}, "")
	if !strings.HasPrefix(st.Text, "octo-owner/reviewer-a is connected") {
		t.Errorf("text = %q", st.Text)
	}
}

// /start with no ?repo= opens the repository's Setup only when the person
// has exactly one; none or two or more (names that differ only in letter
// case count as two) open home; ?repo= opens the one it names.
func TestStartPicksByHowManyRepositories(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		repos []string
		path  string
		to    string
	}{
		{"none", nil, "/start", "/"},
		{"one", []string{"acme/app"}, "/start", "/r/acme/app/setup"},
		{"two", []string{"acme/app", "acme/two"}, "/start", "/"},
		{"two differing only in case", []string{"Northwind/northwind", "northwind/northwind"}, "/start", "/"},
		{"repo names one", []string{"acme/app", "acme/two"}, "/start?repo=acme/two", "/r/acme/two/setup"},
		{"repo names one of two in other case", []string{"Northwind/northwind", "northwind/northwind"}, "/start?repo=northwind/northwind", "/r/northwind/northwind/setup"},
		{"repo names the other of two in other case", []string{"Northwind/northwind", "northwind/northwind"}, "/start?repo=Northwind/northwind", "/r/Northwind/northwind/setup"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			site, s, h, _, _ := firstApp(t)
			h.installed.Store(true)
			c, _ := signIn(t, site, "good")
			s.mu.Lock()
			s.listReposFn = func(context.Context, *http.Request) ([]string, error) { return tc.repos, nil }
			s.mu.Unlock()
			resp, err := c.Get(site.URL + tc.path)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != tc.to {
				t.Fatalf("%s: %d to %q, want 303 to %q", tc.path, resp.StatusCode, resp.Header.Get("Location"), tc.to)
			}
		})
	}
}
