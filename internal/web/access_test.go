package web

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
	"github.com/mergepace/mergepace/internal/ghapp"
	"github.com/mergepace/mergepace/internal/stuck"
)

// #281: a repository page draws at once from a "may open" answer this copy
// confirmed in the last 10 minutes, with the live check behind it; with
// none, only the frame and "Checking you can still open this repository…",
// with no repository data, until the live check answers.

const (
	checkingLine = "Checking you can still open this repository…"
	savedToday   = "Saved Needs you line on Today"
)

// The GitHub App's answers about acme/app's installation, switched by a
// test: installed, removed (404), or no answer until the test ends.
const (
	appInstalled int32 = iota
	appRemoved
	appHangs
)

type appHost struct {
	mode atomic.Int32
	stop chan struct{} // closed when the test ends

	mu      sync.Mutex
	release chan struct{} // closed by stopHang: the hanging reads so far answer
}

// hung is what a hanging read waits for: the end of the test or stopHang.
func (h *appHost) hung() chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.release == nil {
		h.release = make(chan struct{})
	}
	return h.release
}

// stopHang lets every read hanging so far answer (an error), so the
// background behind them ends; later reads follow the mode again.
func (h *appHost) stopHang() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.release != nil {
		close(h.release)
		h.release = nil
	}
}

// accessSite is homeFastSite (the router's reads of the git host never
// answer) with the person's saved list answered, saved Today cards for
// acme/app, a test clock, and the GitHub App on host, whose installation
// answers the test switches.
func accessSite(t *testing.T) (srv *httptest.Server, app *Server, c *http.Client, host *appHost, clock *atomic.Int64, answer func()) {
	t.Helper()
	return accessSiteWith(t, 0)
}

// accessSiteWith is accessSite with at most runs live checks behind pages
// at once (0: accessRunsMax).
func accessSiteWith(t *testing.T, runs int) (srv *httptest.Server, app *Server, c *http.Client, host *appHost, clock *atomic.Int64, answer func()) {
	t.Helper()
	host = &appHost{stop: make(chan struct{})}
	gh := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/installation") {
			http.Error(w, "not here", http.StatusServiceUnavailable)
			return
		}
		switch host.mode.Load() {
		case appInstalled:
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"id":7,"permissions":{"contents":"read"}}`))
		case appRemoved:
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
		default:
			select {
			case <-host.stop:
			case <-host.hung():
			case <-r.Context().Done():
			}
			http.Error(w, "gone", http.StatusServiceUnavailable)
		}
	}))
	t.Cleanup(gh.Close)
	pk, _ := rsa.GenerateKey(rand.Reader, 2048)
	ghApp := ghapp.New(99, pk, gh.URL)
	ghApp.HTTP = githubtest.HTTP(gh)

	lists, snaps := &memRepoLists{}, &MemoryPageSnaps{}
	srv, app, c, key, held, answer := homeFastSite(t, lists, snaps)
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(host.stop) }) }) // runs before homeFastSite's wait
	now := time.Now()
	clock = &atomic.Int64{}
	clock.Store(now.UnixNano())
	// Nothing of the server runs between here and the first page
	// request: its fields are set before any request reads them.
	settleBackground(t, app)
	app.Now = func() time.Time { return time.Unix(0, clock.Load()) }
	app.App = ghApp
	app.accessSeen.runsMax = runs
	// The person's own check hangs with the App's (its answers are kept
	// for minutes, so it is the one asked again first).
	app.setCanSee(func(ctx context.Context, r *http.Request, repo string) (bool, error) {
		if host.mode.Load() == appHangs {
			select {
			case <-host.stop:
			case <-host.hung():
			case <-ctx.Done():
			}
			return false, errors.New("no answer")
		}
		return app.Auth.CanSee(ctx, r, repo)
	})
	if err := lists.SaveRepoList(t.Context(), key, []string{"acme/app"}, now); err != nil {
		t.Fatal(err)
	}
	held.repos = []string{"acme/app"}
	close(held.release)
	saveCards(t, snaps, "acme/app", liveData{Repo: "acme/app", Label: "agent-ready",
		Top:   &overviewCard{Tone: "warn", Title: "1 needs you"},
		Stuck: []stuckLine{{Item: stuck.Item{Kind: "question_settled", Ref: "#7", Since: now.Add(-time.Hour), Why: savedToday}}}}, now)
	return srv, app, c, host, clock, answer
}

// confirm has this copy's live check answer yes for acme/app: one visit
// while the git host answers, and the check behind it ends.
func confirm(t *testing.T, srv *httptest.Server, app *Server, c *http.Client, host *appHost, answer func()) {
	t.Helper()
	answer() // the router's reads end, so the background settles
	host.mode.Store(appInstalled)
	fetch(t, c, srv.URL+"/r/acme/app/today")
	settleBackground(t, app)
}

// A git host that never answers: Today shows its frame and the checking
// line at once, with no repository data, and asks again by itself.
func TestTodayChecksAccessBehindFrame(t *testing.T) {
	t.Parallel()
	srv, _, c, _, _, _ := homeFastSiteRepo(t)
	code, body := fetch(t, c, srv.URL+"/r/acme/app/today")
	if code != http.StatusOK {
		t.Fatalf("Today = %d, want the frame\n%.1500s", code, body)
	}
	for _, want := range []string{checkingLine, `hx-get="/r/acme/app/checking"`, `<a href="/r/acme/app/today" aria-current="page">Today</a>`} {
		if !strings.Contains(body, want) {
			t.Errorf("Today's frame doesn't show %q\n%.2500s", want, body)
		}
	}
	for _, not := range []string{savedToday, "1 needs you", `id="live"`} {
		if strings.Contains(body, not) {
			t.Errorf("Today's frame shows %q before access is known", not)
		}
	}
}

// homeFastSiteRepo is accessSite with the App's reads never answering
// either (the whole git host hangs).
func homeFastSiteRepo(t *testing.T) (*httptest.Server, *Server, *http.Client, *appHost, *atomic.Int64, func()) {
	t.Helper()
	srv, app, c, host, clock, answer := accessSite(t)
	host.mode.Store(appHangs)
	return srv, app, c, host, clock, answer
}

// With a "may open" answer this copy confirmed minutes ago, Today shows its
// saved answer and Needs you at once while the live check hangs; past 10
// minutes that answer isn't used: the frame and the checking line only.
func TestTodayDrawsFromRecentConfirmedAccess(t *testing.T) {
	t.Parallel()
	srv, app, c, host, clock, answer := accessSite(t)
	confirm(t, srv, app, c, host, answer)
	host.mode.Store(appHangs)

	clock.Add(int64(9 * time.Minute))
	code, body := fetch(t, c, srv.URL+"/r/acme/app/today")
	if code != http.StatusOK || !strings.Contains(body, savedToday) || !strings.Contains(body, "1 needs you") || strings.Contains(body, checkingLine) {
		t.Fatalf("Today with a recent answer = %d, want the saved answer\n%.2500s", code, body)
	}
}

// An answer older than 10 minutes (repoListTTL) draws nothing: the frame
// and the checking line, no repository data.
func TestTodayIgnoresOldConfirmedAccess(t *testing.T) {
	t.Parallel()
	srv, app, c, host, clock, answer := accessSite(t)
	confirm(t, srv, app, c, host, answer)
	host.mode.Store(appHangs)

	clock.Add(int64(repoListTTL + time.Second))
	code, body := fetch(t, c, srv.URL+"/r/acme/app/today")
	if code != http.StatusOK || !strings.Contains(body, checkingLine) {
		t.Fatalf("Today with an old answer = %d, want the frame and the checking line\n%.2500s", code, body)
	}
	for _, not := range []string{savedToday, "1 needs you"} {
		if strings.Contains(body, not) {
			t.Errorf("Today shows %q from an answer older than 10 minutes", not)
		}
	}
}

// Access taken away: an action is refused at once (it checks live), and
// once the live check behind a page says no, the next visit is refused
// (not found, as before) without the saved answer; the frame's checking
// part sends the page to reload into that refusal.
func TestRevokedAccessRefusedOnNextRequest(t *testing.T) {
	t.Parallel()
	srv, app, c, host, clock, answer := accessSite(t)
	confirm(t, srv, app, c, host, answer)
	app.App.ForgetRepo("acme", "app") // uninstalled: the App is asked again
	host.mode.Store(appRemoved)

	form := url.Values{"title": {"Do it"}}
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/r/acme/app/tasks/add", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", srv.URL)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("an action after access was taken away = %d, want 404", resp.StatusCode)
	}

	// The action's no is kept in place of the yes: each page is
	// refused at once.
	refused := func(page string) {
		t.Helper()
		code, body := fetch(t, c, srv.URL+"/r/acme/app/"+page)
		if !refusedPage(code, body) {
			t.Errorf("%s after access was taken away = %d\n%.1500s", page, code, mainOf(body))
		}
	}
	refused("today")
	refused("tasks")

	// Once that no is older than the window, a check that ends after the
	// frame: the frame asks again, is told to reload, and the reload is
	// refused with that check's no, while the git host hangs again.
	settleBackground(t, app)
	app.frameAfterFn = firedAfter
	clock.Add(int64(repoListTTL))
	host.mode.Store(appHangs)
	if code, body := fetch(t, c, srv.URL+"/r/acme/app/today"); code != http.StatusOK || !strings.Contains(body, checkingLine) {
		t.Fatalf("Today while the check hangs = %d\n%.1500s", code, body)
	}
	ask := func() *http.Response {
		resp, _ := hxGet(t, c, srv.URL+"/r/acme/app/checking")
		return resp
	}
	if resp := ask(); resp.StatusCode != http.StatusOK || resp.Header.Get("HX-Refresh") != "" {
		t.Errorf("checking part while the check runs = %d, HX-Refresh %q; want to ask again", resp.StatusCode, resp.Header.Get("HX-Refresh"))
	}
	host.mode.Store(appRemoved)
	host.stopHang()
	settleBackground(t, app)
	if resp := ask(); resp.StatusCode != http.StatusOK || resp.Header.Get("HX-Refresh") != "true" {
		t.Errorf("checking part after the check = %d, HX-Refresh %q; want a reload", resp.StatusCode, resp.Header.Get("HX-Refresh"))
	}
	host.mode.Store(appHangs)
	refused("today")
}

// Work behaves as Today: the board from a recent confirmed answer, the
// frame once that answer is older than 10 minutes and the check hangs.
func TestWorkChecksAccessBehindFrame(t *testing.T) {
	t.Parallel()
	srv, app, c, host, clock, answer := accessSite(t)
	confirm(t, srv, app, c, host, answer)
	host.mode.Store(appHangs)
	clock.Add(int64(time.Minute))
	code, body := fetch(t, c, srv.URL+"/r/acme/app/tasks")
	if code != http.StatusOK || strings.Contains(body, checkingLine) || !strings.Contains(body, `id="work-board"`) {
		t.Fatalf("Work with a recent answer = %d, want the board\n%.2500s", code, body)
	}
	clock.Add(int64(repoListTTL))
	code, body = fetch(t, c, srv.URL+"/r/acme/app/tasks")
	if code != http.StatusOK || !strings.Contains(body, checkingLine) || strings.Contains(body, `id="work-board"`) ||
		!strings.Contains(body, `<a href="/r/acme/app/tasks" aria-current="page">Work</a>`) {
		t.Fatalf("Work with an old answer while the check hangs = %d, want the frame and the checking line\n%.2500s", code, body)
	}
}

// The answers kept are capped (person and repository); past the cap the
// least recently used goes first.
func TestAccessSeenCapped(t *testing.T) {
	t.Parallel()
	var a accessSeen
	a.mu.Lock()
	defer a.mu.Unlock()
	for i := range accessSeenKept {
		a.entryLocked("u1 acme/r"+itoa(i), true)
	}
	a.entryLocked("u1 acme/r0", false) // used again: now the newest
	a.entryLocked("u2 acme/new", true)
	if len(a.by) != accessSeenKept || a.order.Len() != accessSeenKept {
		t.Fatalf("kept %d (%d in order), want %d", len(a.by), a.order.Len(), accessSeenKept)
	}
	if a.entryLocked("u1 acme/r1", false) != nil {
		t.Error("the least recently used answer stayed past the cap")
	}
	for _, key := range []string{"u1 acme/r0", "u2 acme/new"} {
		if a.entryLocked(key, false) == nil {
			t.Errorf("%s was dropped", key)
		}
	}
}

// isFrame reports whether body is a repository page's frame while access
// is checked: the checking line, with tab current, and nothing saved.
func isFrame(body, tab string) bool {
	return strings.Contains(body, checkingLine) && strings.Contains(body, tab) && !strings.Contains(body, savedToday)
}

// Team, Rules, Report and a task's page behave as Today and Work: the page
// from a recent answer, the frame from an old one, and refused once the
// live check behind the page said no.
func TestRepoPagesUseRecentAccess(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ page, tab string }{
		{"team", `<a href="/r/acme/app/team" aria-current="page">Team</a>`},
		{"rules", `<a href="/r/acme/app/rules" aria-current="page">Rules</a>`},
		{"report", "Report"},
		{"task/41", `<a href="/r/acme/app/tasks" aria-current="page">Work</a>`},
	} {
		t.Run(strings.ReplaceAll(c.page, "/", "-")+"-recent-then-old", func(t *testing.T) {
			t.Parallel()
			srv, app, b, host, clock, answer := accessSite(t)
			confirm(t, srv, app, b, host, answer)
			host.mode.Store(appHangs)
			clock.Add(int64(time.Minute))
			code, body := fetch(t, b, srv.URL+"/r/acme/app/"+c.page)
			if code != http.StatusOK || strings.Contains(body, checkingLine) || !strings.Contains(body, c.tab) {
				t.Fatalf("%s with a recent answer = %d, want the page\n%.2000s", c.page, code, body)
			}
			clock.Add(int64(repoListTTL))
			if code, body := fetch(t, b, srv.URL+"/r/acme/app/"+c.page); code != http.StatusOK || !isFrame(body, c.tab) {
				t.Fatalf("%s with an old answer = %d, want the frame\n%.2000s", c.page, code, body)
			}
		})
		t.Run(strings.ReplaceAll(c.page, "/", "-")+"-revoked", func(t *testing.T) {
			t.Parallel()
			srv, app, b, host, _, answer := accessSite(t)
			confirm(t, srv, app, b, host, answer)
			app.App.ForgetRepo("acme", "app")
			host.mode.Store(appRemoved)
			fetch(t, b, srv.URL+"/r/acme/app/"+c.page) // from the kept yes; the check behind it says no
			settleBackground(t, app)
			if code, body := fetch(t, b, srv.URL+"/r/acme/app/"+c.page); !refusedPage(code, body) {
				t.Errorf("%s after the live check said no = %d\n%.1500s", c.page, code, mainOf(body))
			}
		})
	}
}

// One account's yes is never used for another account: the frame only.
func TestRecentAccessIsPerAccount(t *testing.T) {
	t.Parallel()
	srv, app, c, host, clock, _ := accessSite(t)
	host.mode.Store(appHangs)
	mine, ok := app.accessKey(requestAs(t, srv, c), "acme/app")
	if !ok || mine == "u2 acme/app" {
		t.Fatalf("the person's key is %q", mine)
	}
	a := &app.accessSeen
	a.mu.Lock()
	a.entryLocked("u2 acme/app", true).yes = time.Unix(0, clock.Load()) // another account confirmed it just now
	a.mu.Unlock()
	if code, body := fetch(t, c, srv.URL+"/r/acme/app/today"); code != http.StatusOK || !isFrame(body, "Today") {
		t.Errorf("Today with another account's answer = %d, want the frame\n%.1500s", code, body)
	}
}

// A yes dated after now (the clock went back) is never used.
func TestRecentAccessFromFutureIgnored(t *testing.T) {
	t.Parallel()
	srv, app, c, host, clock, answer := accessSite(t)
	confirm(t, srv, app, c, host, answer)
	host.mode.Store(appHangs)
	clock.Add(-int64(time.Minute))
	if code, body := fetch(t, c, srv.URL+"/r/acme/app/today"); code != http.StatusOK || !isFrame(body, "Today") {
		t.Errorf("Today with a yes from the future = %d, want the frame\n%.1500s", code, body)
	}
}

// A yes from a check asked before a no (it finished after it), or asked at
// the same instant, is not kept; one asked later is.
func TestRecentAccessLaterNoWins(t *testing.T) {
	t.Parallel()
	srv, app, c, host, clock, _ := accessSite(t)
	host.mode.Store(appHangs)
	r := requestAs(t, srv, c)
	key, _ := app.accessKey(r, "acme/app")
	t0 := time.Unix(0, clock.Load())
	kept := func() time.Time {
		a := &app.accessSeen
		a.mu.Lock()
		defer a.mu.Unlock()
		if e := a.entryLocked(key, false); e != nil {
			return e.yes
		}
		return time.Time{}
	}
	app.noteAccess(r, map[string]bool{"acme/app": false}, true, t0.Add(-time.Second))
	app.noteAccess(r, map[string]bool{"acme/app": true}, true, t0.Add(-2*time.Second)) // asked earlier, ends later
	if !kept().IsZero() {
		t.Error("a yes asked before a no was kept")
	}
	app.noteAccess(r, map[string]bool{"acme/app": true}, true, t0.Add(-time.Second)) // asked with the no
	if !kept().IsZero() {
		t.Error("a yes asked at the same instant as a no was kept")
	}
	if code, body := fetch(t, c, srv.URL+"/r/acme/app/today"); !refusedPage(code, body) {
		t.Errorf("Today after the no = %d, want a refusal\n%.1500s", code, mainOf(body))
	}
	host.stopHang() // the check behind that page ends (no answer: a no asked at t0)
	settleBackground(t, app)
	app.noteAccess(r, map[string]bool{"acme/app": true}, true, t0.Add(time.Second))
	if !kept().Equal(t0.Add(time.Second)) {
		t.Errorf("a yes asked after the no wasn't kept: %v", kept())
	}
}

// An htmx request for a page checks live even with a recent yes, and a
// page opened from a kept yes doesn't count as a visit that starts the
// repository's background work; one checked live does.
func TestRecentAccessOnlyForFirstPaint(t *testing.T) {
	t.Parallel()
	srv, app, c, host, clock, answer := accessSite(t)
	confirm(t, srv, app, c, host, answer)
	active := func() time.Time {
		q := app.queue()
		q.mu.Lock()
		defer q.mu.Unlock()
		if p := q.paces["acme/app"]; p != nil {
			return p.active
		}
		return time.Time{}
	}

	host.mode.Store(appHangs)
	clock.Add(int64(time.Minute))
	if code, body := fetch(t, c, srv.URL+"/r/acme/app/today"); code != http.StatusOK || !strings.Contains(body, savedToday) {
		t.Fatalf("Today from the kept yes = %d\n%.1500s", code, body)
	}
	if now := time.Unix(0, clock.Load()); !active().Before(now) {
		t.Error("a visit from a kept yes counted as the repository's visit")
	}
	host.stopHang()
	settleBackground(t, app)

	host.mode.Store(appInstalled)
	app.noteAccess(requestAs(t, srv, c), map[string]bool{"acme/app": true}, true, time.Unix(0, clock.Load()).Add(time.Second))
	clock.Add(int64(2 * time.Second))
	if resp, _ := hxGet(t, c, srv.URL+"/r/acme/app/today"); resp.StatusCode != http.StatusOK {
		t.Fatalf("htmx Today checked live = %d", resp.StatusCode)
	}
	if now := time.Unix(0, clock.Load()); !active().Equal(now) {
		t.Errorf("a visit checked live didn't count: active %v, now %v", active(), now)
	}

	app.App.ForgetRepo("acme", "app")
	host.mode.Store(appRemoved)
	if resp, body := hxGet(t, c, srv.URL+"/r/acme/app/today"); resp.StatusCode != http.StatusNotFound || strings.Contains(body, savedToday) {
		t.Errorf("htmx Today with a recent yes, access gone = %d, want a live refusal\n%.800s", resp.StatusCode, body)
	}
}

// A repository this copy knows the app was removed from, or suspended on,
// never draws from a recent yes, and the mark stays.
func TestRecentAccessIgnoredWhenRemoved(t *testing.T) {
	t.Parallel()
	for _, suspended := range []bool{false, true} {
		t.Run(map[bool]string{false: "removed", true: "suspended"}[suspended], func(t *testing.T) {
			t.Parallel()
			srv, app, c, host, _, answer := accessSite(t)
			confirm(t, srv, app, c, host, answer)
			host.mode.Store(appHangs)
			if suspended {
				app.markSuspended("acme/app")
			} else {
				app.markRemoved("acme/app")
			}
			code, body := fetch(t, c, srv.URL+"/r/acme/app/today")
			if strings.Contains(body, savedToday) || (code == http.StatusOK && !isFrame(body, "Today")) {
				t.Errorf("Today after the app was %s = %d, want the frame or a refusal\n%.1500s", map[bool]string{false: "removed", true: "suspended"}[suspended], code, body)
			}
			if _, known := app.removedAt("acme/app"); !known {
				t.Error("the page cleared the mark")
			}
		})
	}
}

// Live checks behind pages are capped: past the cap a page without a
// recent yes shows its frame without starting one, and its checking part
// sends it to try again.
func TestAccessChecksCapped(t *testing.T) {
	t.Parallel()
	srv, _, c, host, _, _ := accessSiteWith(t, 1)
	host.mode.Store(appHangs)
	for _, repo := range []string{"acme/app", "acme/web"} {
		if code, body := fetch(t, c, srv.URL+"/r/"+repo+"/today"); code != http.StatusOK || !strings.Contains(body, checkingLine) {
			t.Fatalf("%s while checks hang = %d\n%.1500s", repo, code, body)
		}
	}
	for repo, refresh := range map[string]string{"acme/app": "", "acme/web": "true"} {
		resp, _ := hxGet(t, c, srv.URL+"/r/"+repo+"/checking")
		if resp.StatusCode != http.StatusOK || resp.Header.Get("HX-Refresh") != refresh {
			t.Errorf("%s checking part = %d, HX-Refresh %q, want %q", repo, resp.StatusCode, resp.Header.Get("HX-Refresh"), refresh)
		}
	}
}

// hxGet asks u from c as htmx does and returns the answer and its body.
func hxGet(t *testing.T, c *http.Client, u string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, u, nil)
	req.Header.Set("HX-Request", "true")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

// refusedPage reports whether a page answered a refusal with nothing of
// the repository: not found, or, for a repository Mergepace knew, "Mergepace
// was removed from this repository" (removedPage).
func refusedPage(code int, body string) bool {
	if strings.Contains(body, savedToday) || strings.Contains(body, checkingLine) {
		return false
	}
	return code == http.StatusNotFound && strings.Contains(body, "acme/app on GitHub") ||
		code == http.StatusOK && strings.Contains(body, removedCard)
}

// mainOf is body from its <main> on, for a failure's message.
func mainOf(body string) string {
	if i := strings.Index(body, "<main"); i >= 0 {
		return body[i:]
	}
	return body
}
