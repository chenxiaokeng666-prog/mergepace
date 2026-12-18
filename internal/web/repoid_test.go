package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/mergerule"
	"github.com/mergepace/mergepace/internal/settings"
)

// repoIDHost answers RepoIDs.Fetch: the repositories at each name now; a
// name it doesn't have can't be read (the code host unreachable).
type repoIDHost struct {
	mu  sync.Mutex
	ids map[string]string
	n   int // reads
}

func (h *repoIDHost) set(repo, id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ids == nil {
		h.ids = map[string]string{}
	}
	h.ids[strings.ToLower(repo)] = id
}

func (h *repoIDHost) fetch(ctx context.Context, owner, name string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err // as the code host's client: a caller that gave up reads nothing
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.n++
	if id := h.ids[strings.ToLower(owner+"/"+name)]; id != "" {
		return id, nil
	}
	return "", errors.New("unreachable")
}

// saveWithID saves st as a server does, which saves settings only while
// the repository's ID (st.RepoID) can be read: h answers that ID for the
// save, then what it answered before ("" when it couldn't be read).
func saveWithID(t *testing.T, app *Server, h *repoIDHost, st settings.Settings) {
	t.Helper()
	h.mu.Lock()
	before := h.ids[strings.ToLower(st.Repo)]
	h.mu.Unlock()
	h.set(st.Repo, st.RepoID)
	err := app.Settings.Set(st)
	h.set(st.Repo, before)
	if err != nil {
		t.Fatal(err)
	}
}

// withRepoIDs wires repository IDs as runServe does: access keys and saved
// settings both read them, so settings saved while an ID can't be read are
// refused as on a real server. The cache is kept zero-length (the clock
// moves on each read), so each call reads h.
func withRepoIDs(app *Server, h *repoIDHost) {
	var mu sync.Mutex
	clock := time.Now()
	app.RepoIDs = &github.RepoIDs{Fetch: h.fetch, Now: func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		clock = clock.Add(24 * time.Hour)
		return clock
	}}
	app.Issued.CurrentID = app.CurrentRepoID
	if app.Settings != nil {
		app.Settings.CurrentID = app.CurrentRepoID
	}
}

// While a token's repository ID can't be read, the API answers 503 with
// Retry-After (the token isn't refused for good, and it isn't counted as a
// failed sign-in); a token for a replaced repository is refused.
func TestAPITokenWhileRepoIDUnknown(t *testing.T) {
	t.Parallel()

	app, srv := tokenServer(t)
	h := &repoIDHost{}
	withRepoIDs(app, h)
	host := app.GitHub.Host()
	tok, c, err := app.Tokens.MakeFor(agenttoken.Repo{Name: "acme/app", Host: host, ID: "42"}, "octo", 0, false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Issued.Add(c, time.Now()); err != nil {
		t.Fatal(err)
	}
	next := func() (int, string, string) {
		req, _ := http.NewRequest("POST", srv.URL+"/api/v1/next", strings.NewReader(`{"repo":"acme/app","agent":"a1"}`))
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header.Get("Retry-After"), string(b)
	}
	// More calls than rateFails allows failed sign-ins.
	for i := 0; i < rateFails+5; i++ {
		if code, retry, body := next(); code != http.StatusServiceUnavailable || retry == "" {
			t.Fatalf("ID unknown, call %d: %d Retry-After=%q %s; want 503 with Retry-After", i, code, retry, body)
		}
	}
	h.set("acme/app", "42")
	if code, _, body := next(); code != http.StatusOK {
		t.Fatalf("ID readable again: %d %s; want 200 (not blocked as failed sign-ins)", code, body)
	}
	h.set("acme/app", "43")
	if code, _, body := next(); code != http.StatusUnauthorized {
		t.Fatalf("replaced: %d %s; want 401", code, body)
	}
}

// The Connect page's keys record the repository's ID, and none is made
// while the ID can't be read.
func TestMakeTokenRecordsRepoID(t *testing.T) {
	t.Parallel()

	site, _, app := signinApp(t)
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	withPermission(t, app, "write")
	h := &repoIDHost{}
	withRepoIDs(app, h)
	c, _ := signIn(t, site, "good")
	post := func() string {
		req, _ := http.NewRequest(http.MethodPost, site.URL+"/connect/tokens", strings.NewReader(url.Values{"repo": {"acme/app"}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", site.URL)
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	if body := post(); !strings.Contains(body, "needs it to make this") || strings.Contains(body, agenttoken.Prefix) {
		t.Fatalf("ID unknown: want errRepoIDNow and no key, got %q", body)
	}
	if n := len(app.Issued.Live(time.Now())); n != 0 {
		t.Fatalf("%d keys made while the ID was unknown, want 0", n)
	}
	h.set("acme/app", "42")
	post()
	live := app.Issued.Live(time.Now())
	if len(live) != 1 || live[0].Host != app.GitHub.Host() || live[0].RepoID != "42" {
		t.Fatalf("keys: %+v; want one recording ID 42", live)
	}
}

// A launcher added through the API records the repository's ID; while the
// ID can't be read none is added, and the answer is 503 with Retry-After.
func TestAddLauncherRecordsRepoID(t *testing.T) {
	t.Parallel()

	app, u, db := launcherServer(t)
	h := &repoIDHost{}
	withRepoIDs(app, h)
	body := `{"repo":"acme/app","kind":"pasted","role":"builder","url":"` + fakeURL + `","secret":"tok-123"}`
	req, _ := http.NewRequest("POST", u, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+sharedToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Retry-After") == "" || !strings.Contains(string(b), "needs it to make this") {
		t.Fatalf("ID unknown: %d Retry-After=%q %s; want 503 with Retry-After and errRepoIDNow", resp.StatusCode, resp.Header.Get("Retry-After"), b)
	}
	if len(db.saved) != 0 {
		t.Fatalf("launchers added while the ID was unknown: %+v", db.saved)
	}
	h.set("acme/app", "42")
	code, out := call(t, "POST", u, sharedToken, body)
	if code != http.StatusCreated {
		t.Fatalf("ID readable: %d %s", code, out)
	}
	var v launcherView
	decodeJSON(t, out, &v)
	if l := db.saved[v.ID]; l.Host != app.GitHub.Host() || l.RepoID != "42" {
		t.Fatalf("saved Host %q RepoID %q; want %q and 42", l.Host, l.RepoID, app.GitHub.Host())
	}
}

// A waiting worker's launcher rows aren't made while the repository's ID
// can't be read; the next wait makes them, with the ID.
func TestWorkerRowsRecordRepoID(t *testing.T) {
	t.Parallel()

	app, srv, db := workHubServer(t)
	h := &repoIDHost{}
	withRepoIDs(app, h)
	host := app.GitHub.Host()
	// The worker key's own check passes (its ID was confirmed); only the
	// reads for the new rows fail.
	app.Issued.CurrentID = func(context.Context, string) (string, string) { return host, "42" }
	now := time.Now()
	tok, c, err := app.Tokens.MakeWorkerFor([]agenttoken.Repo{{Name: "acme/app", Host: host, ID: "42"}}, "builder", "", 0, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Issued.Add(c, now); err != nil {
		t.Fatal(err)
	}
	id := workerRowID("acme/app", "builder", "standard")
	if st, out := getJSON(t, srv.URL+"/api/v1/work/wait?tiers=standard", tok); st != http.StatusOK {
		t.Fatalf("wait, ID unknown: %d %v", st, out)
	}
	db.mu.Lock()
	_, made := db.saved[id]
	db.mu.Unlock()
	if made {
		t.Fatal("a worker launcher was made while the repository's ID couldn't be read")
	}
	h.set("acme/app", "42")
	if st, out := getJSON(t, srv.URL+"/api/v1/work/wait?tiers=standard", tok); st != http.StatusOK {
		t.Fatalf("wait, ID readable: %d %v", st, out)
	}
	db.mu.Lock()
	l, made := db.saved[id]
	db.mu.Unlock()
	if !made || l.Host != host || l.RepoID != "42" {
		t.Fatalf("worker launcher %+v (made %v); want one recording ID 42", l, made)
	}
}

// A worker key from the CLI sign-in records its repositories' IDs; while
// one can't be read none is made, and the answer is 503.
func TestWorkerKeyRecordsRepoID(t *testing.T) {
	t.Parallel()

	srv, app, gh, c := signedInMergeSite(t)
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	gh.mu.Lock()
	gh.perm = "write"
	gh.mu.Unlock()
	forgetPerms(app)
	h := &repoIDHost{}
	withRepoIDs(app, h)
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	approve := func() *http.Response {
		v := url.Values{"port": {"54321"}, "state": {"state-0123456789abcdef"}, "challenge": {pkce(strings.Repeat("v", 43))}, "role": {"builder"}, "repo": {"acme/app"}}
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/cli/login", strings.NewReader(v.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", srv.URL)
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return resp
	}
	if r := approve(); r.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("ID unknown: %d; want 503", r.StatusCode)
	}
	if n := liveWorkerKeys(app); n != 0 {
		t.Fatalf("%d access keys made while the ID was unknown, want 0", n)
	}
	h.set("acme/app", "42")
	if r := approve(); r.StatusCode != http.StatusSeeOther {
		t.Fatalf("ID readable: %d; want 303", r.StatusCode)
	}
	live := app.Issued.Live(time.Now())
	if len(live) != 1 || live[0].Kind != agenttoken.KindWorker || live[0].Host != app.GitHub.Host() || !slices.Equal(live[0].RepoIDs, []string{"42"}) {
		t.Fatalf("keys: %+v; want one access key recording ID 42", live)
	}
}

// While the repository's ID can't be read, nothing reads the merge rules
// saved under the name (policyChecked): the brake holds every merge with
// why, a trusted reviewer account in the saved rules doesn't count, and
// the risky-files list is left to the router's own.
func TestMergeRulesWhileRepoIDUnknown(t *testing.T) {
	t.Parallel()

	app, _ := approvedSite(t, true)
	if _, _, err := app.Settings.Update("acme/app", func(st *settings.Settings) {
		p := mergerule.Default()
		p.Reviewers = []string{"trusted[bot]"}
		st.Merge = &p
	}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if why, _ := app.brakeWhyChecked(ctx, "acme/app"); why != "" {
		t.Fatalf("ID readable (no IDs kept): brake %q; want none", why)
	}
	if !app.reviewerWritesOn(ctx, "acme/app", app.repoIDOnce(ctx, "acme/app"), "trusted[bot]", 42, keptReviewsOn(app, "trusted[bot]", 42)) {
		t.Fatal("ID readable: the trusted reviewer account doesn't count")
	}
	h := &repoIDHost{}
	withRepoIDs(app, h)
	if why, _ := app.brakeWhyChecked(ctx, "acme/app"); !strings.Contains(why, "ID") {
		t.Errorf("ID unknown: brake %q; want it to hold, saying the ID can't be read", why)
	}
	if !app.brakeHolds(ctx, "acme/app") {
		t.Error("ID unknown: the brake doesn't hold")
	}
	app.GitHub = nil // no write-access lookup: only the trusted list could count
	if app.reviewerWritesOn(ctx, "acme/app", app.repoIDOnce(ctx, "acme/app"), "trusted[bot]", 42, keptReviewsOn(app, "trusted[bot]", 42)) {
		t.Error("ID unknown: the trusted reviewer account saved under the name counts")
	}
	if p := app.RiskyPaths(context.Background(), "acme/app"); p != nil {
		t.Errorf("ID unknown: risky paths %v; want none (the router's own)", p)
	}
}

// #2259: a notification pass reads the repository's ID once
// (repoIDOnce), for the merge rules and who built each pull request
// alike, however many reviews it checks.
func TestReviewerWritesReadsRepoIDOnce(t *testing.T) {
	t.Parallel()

	app, h := idApp(t, func(st *settings.Settings) {
		p := mergerule.Default()
		p.Review.OtherPerson = true
		p.Reviewers = []string{"trusted[bot]"}
		st.Merge = &p
	})
	ctx := context.Background()
	app.noteBuilders("acme/app", 42, builtFor{repoID: app.readRepoID(ctx, "acme/app").key(), head: "abc1234def", logins: map[string]bool{"dev": true}}, true, app.Now())
	review := []reviewOn{{commit: "abc1234", at: app.Now()}}
	h.mu.Lock()
	before := h.n
	h.mu.Unlock()
	rid := app.repoIDOnce(ctx, "acme/app")
	for range 3 {
		if !app.reviewerWritesOn(ctx, "acme/app", rid, "trusted[bot]", 42, review) {
			t.Fatal("the trusted reviewer's review on #42 doesn't count")
		}
		if app.reviewerWritesOn(ctx, "acme/app", rid, "dev", 42, review) {
			t.Fatal("the builder's review on #42 counts")
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if n := h.n - before; n != 1 {
		t.Errorf("the ID read %d times in one pass, want once", n)
	}
}
