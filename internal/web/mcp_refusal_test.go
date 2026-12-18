package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
	"github.com/mergepace/mergepace/internal/ghapp"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/mcp"
	"github.com/mergepace/mergepace/internal/oauth"
	"github.com/mergepace/mergepace/internal/route"
)

// refusalHost is a fake GitHub where the app is installed on every
// repository and each person's permission on each repository is set by
// the test; it counts permission lookups per repository and person.
type refusalHost struct {
	mu    sync.Mutex
	perms map[string]string // "repo|login" → permission, or "error": a 400 (a 5xx would be retried, with waits)
	calls map[string]int    // "repo|login" → lookups
}

func (h *refusalHost) set(repo, login, perm string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.perms[repo+"|"+login] = perm
}

func (h *refusalHost) count(repo, login string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.calls[repo+"|"+login]
}

func (h *refusalHost) total() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, c := range h.calls {
		n += c
	}
	return n
}

// refusalApp is connectorApp on a refusalHost, with a clock the test moves.
func refusalApp(t *testing.T) (*Server, *refusalHost, func(time.Duration)) {
	t.Helper()
	_, app := connectorApp(t, "write")
	h := &refusalHost{perms: map[string]string{}, calls: map[string]int{}}
	ids := map[string]int{"octo": 1, "bob": 2}
	gh := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		switch {
		case r.URL.Path == "/app/installations/7/access_tokens":
			io.WriteString(w, `{"token":"ghs_x","expires_at":"2099-01-01T00:00:00Z"}`)
		case len(parts) == 4 && parts[0] == "repos" && parts[3] == "installation":
			io.WriteString(w, `{"id":7}`)
		case len(parts) == 6 && parts[0] == "repos" && parts[3] == "collaborators" && parts[5] == "permission":
			k := parts[1] + "/" + parts[2] + "|" + parts[4]
			h.mu.Lock()
			h.calls[k]++
			p, ok := h.perms[k]
			h.mu.Unlock()
			if !ok {
				p = "none"
			}
			if p == "error" {
				w.WriteHeader(http.StatusBadRequest)
				io.WriteString(w, `{"message":"Server Error"}`)
				return
			}
			fmt.Fprintf(w, `{"permission":%q,"user":{"id":%d}}`, p, ids[parts[4]])
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(gh.Close)
	app.App = ghapp.New(1, mcpAppKey(t), gh.URL)
	app.App.HTTP = githubtest.HTTP(gh)
	app.GitHub = &github.Client{BaseURL: gh.URL, HTTP: githubtest.HTTP(gh), RepoToken: app.App.RepoToken}
	var mu sync.Mutex
	now := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	return app, h, func(d time.Duration) { mu.Lock(); now = now.Add(d); mu.Unlock() }
}

func asPerson(login string, id int64) context.Context {
	return context.WithValue(context.Background(), mcpUserKey{}, &oauth.User{Login: login, ID: id})
}

// #1643: write calls naming another organization's repository reuse a
// refusal for a minute instead of asking GitHub each time.
func TestConnectorRefusalIsReusedForAMinute(t *testing.T) {
	t.Parallel()

	app, h, advance := refusalApp(t)
	ctx := asPerson("octo", 1)
	for i := 0; i < 50; i++ {
		if err := app.need(ctx, "victim/repo", true); err == nil {
			t.Fatal("write allowed without access")
		}
	}
	if n := h.count("victim/repo", "octo"); n != 1 {
		t.Fatalf("50 writes within a minute asked GitHub %d times, want 1", n)
	}
	advance(time.Minute)
	for i := 0; i < 50; i++ {
		app.need(ctx, "victim/repo", true)
	}
	if n := h.count("victim/repo", "octo"); n != 2 {
		t.Fatalf("after a minute GitHub was asked %d times in all, want 2", n)
	}
}

// A refused "read" that becomes "write" on GitHub is allowed once the kept
// refusal is a minute old; a kept "write" is always asked again.
func TestConnectorKeptAnswersForWrites(t *testing.T) {
	t.Parallel()

	app, h, advance := refusalApp(t)
	ctx := asPerson("octo", 1)
	h.set("acme/app", "octo", "read")
	if err := app.need(ctx, "acme/app", true); !strings.Contains(userErr(err), "can only read") {
		t.Fatalf("read only: %v", err)
	}
	h.set("acme/app", "octo", "write")
	advance(30 * time.Second)
	if err := app.need(ctx, "acme/app", true); err == nil {
		t.Fatal("a refusal 30 seconds old was not reused")
	}
	advance(30 * time.Second)
	if err := app.need(ctx, "acme/app", true); err != nil {
		t.Fatalf("write access given a minute ago: %v", err)
	}
	before := h.count("acme/app", "octo")
	for i := 0; i < 3; i++ {
		if err := app.need(ctx, "acme/app", true); err != nil {
			t.Fatal(err)
		}
	}
	if n := h.count("acme/app", "octo") - before; n != 3 {
		t.Fatalf("3 writes with a kept write asked GitHub %d times, want 3", n)
	}
	h.set("acme/app", "octo", "none")
	if err := app.need(ctx, "acme/app", true); err == nil {
		t.Fatal("write allowed from a kept answer after access was removed")
	}
}

// A lookup error is never kept and never counts as a refusal.
func TestConnectorLookupErrorIsNotKept(t *testing.T) {
	t.Parallel()

	app, h, _ := refusalApp(t)
	ctx := asPerson("octo", 1)
	h.set("acme/app", "octo", "error")
	for i := 0; i < refusedLimit+5; i++ {
		if err := app.need(ctx, "acme/app", true); userErr(err) != accessCheckFailed {
			t.Fatalf("during the error: %v, want %q", err, accessCheckFailed)
		}
	}
	if n := h.count("acme/app", "octo"); n != refusedLimit+5 {
		t.Fatalf("GitHub asked %d times, want each time (errors aren't kept)", n)
	}
	h.set("acme/app", "octo", "write")
	if err := app.need(ctx, "acme/app", true); err != nil {
		t.Fatalf("after the error: %v (errors must not count as refusals)", err)
	}
}

// 20 refusals in 10 minutes refuse the person's next write checks without
// asking GitHub, until the oldest is 10 minutes old; another person and a
// repository with a kept "write" aren't affected.
func TestConnectorTooManyRefusals(t *testing.T) {
	t.Parallel()

	app, h, advance := refusalApp(t)
	octo, bob := asPerson("octo", 1), asPerson("bob", 2)
	h.set("acme/app", "octo", "write")
	if err := app.need(octo, "acme/app", true); err != nil { // keeps "write"
		t.Fatal(err)
	}
	for i := 0; i < refusedLimit; i++ {
		if err := app.need(octo, fmt.Sprintf("victim/r%d", i), true); err == nil {
			t.Fatal("write allowed without access")
		}
		advance(10 * time.Second)
	}
	before := h.total()
	err := app.need(octo, "victim/r99", true)
	want := "Too many changes were refused for octo in the last 10 minutes. Try again after 12:10 UTC."
	if userErr(err) != want {
		t.Fatalf("21st refusal: %v, want %q", err, want)
	}
	if n := h.total() - before; n != 0 {
		t.Fatalf("the 21st check asked GitHub %d times, want 0", n)
	}
	// Repositories with a kept write are still asked, and allowed.
	if err := app.need(octo, "acme/app", true); err != nil {
		t.Fatalf("kept write during the hold: %v", err)
	}
	// Another person isn't held.
	h.set("victim/r99", "bob", "write")
	if err := app.need(bob, "victim/r99", true); err != nil {
		t.Fatalf("bob: %v", err)
	}
	// Once the oldest refusal is 10 minutes old, GitHub is asked again.
	advance(10*time.Minute - refusedLimit*10*time.Second)
	h.set("victim/r99", "octo", "write")
	if err := app.need(octo, "victim/r99", true); err != nil {
		t.Fatalf("after the hold: %v", err)
	}
}

// can_merge's Agents-seen check uses the kept answer, not a fresh one.
func TestConnectorCanMergeSeenUsesKeptAnswer(t *testing.T) {
	t.Parallel()

	app, h, _ := refusalApp(t)
	ctx := asPerson("octo", 1)
	h.set("acme/app", "octo", "write")
	for i := 0; i < 3; i++ {
		if !app.keptWrite(ctx, "acme/app") {
			t.Fatal("kept write not seen")
		}
	}
	if n := h.count("acme/app", "octo"); n != 1 {
		t.Fatalf("3 checks asked GitHub %d times, want 1", n)
	}
	if app.keptWrite(ctx, "victim/repo") {
		t.Fatal("no access counted as write")
	}
}

// claim_task refuses paths with invisible or control characters, or naming
// the whole repository, before anything is recorded; a leading "./" is
// trimmed.
func TestConnectorClaimRefusesInvisiblePaths(t *testing.T) {
	t.Parallel()

	octo := context.WithValue(context.Background(), mcpUserKey{}, &oauth.User{Login: "octo", ID: 1})
	_, app := connectorApp(t, "write")
	var tool mcp.Tool
	for _, tl := range app.mcpTools(httptest.NewRequest("POST", "/mcp", nil)) {
		if tl.Name == "claim_task" {
			tool = tl
		}
	}
	if d := tool.InputSchema["properties"].(map[string]any)["paths"].(map[string]any)["description"].(string); !strings.Contains(d, "backtick, invisible or control characters") {
		t.Fatalf("claim_task's paths don't say the rule: %q", d)
	}
	for name, p := range map[string]string{
		"bidi override":    "web/\u202eindex.html",
		"zero-width space": "web/index\u200b.html",
		"NUL":              "web/index\u0000.html",
		"whole repository": "**",
	} {
		b, _ := json.Marshal(map[string]any{"repo": "acme/app", "agent": "odd-1", "task": "fix-login", "paths": []string{"docs/a.md", p}})
		if _, err := tool.Call(octo, b); err == nil || err.Error() != route.PathRule {
			t.Errorf("%s: %v, want the path rule", name, err)
		}
	}
	if got := app.Router.Leases.Active("acme/app", time.Now()); len(got) != 0 {
		t.Fatalf("a refused claim was saved: %+v", got)
	}
	if seen, _ := app.SeenAgents.Store.AgentsSeen(context.Background(), "acme/app"); len(seen) != 0 {
		t.Fatalf("a refused claim's agent was seen: %+v", seen)
	}

	if _, err := tool.Call(octo, json.RawMessage(`{"repo":"acme/app","agent":"odd-1","task":"fix-login","paths":["./docs/a.md"]}`)); err != nil {
		t.Fatal(err)
	}
	if got := app.Router.Leases.Active("acme/app", time.Now()); len(got) != 1 || !slices.Equal(got[0].Paths, []string{"docs/a.md"}) {
		t.Fatalf("claims %+v, want one on docs/a.md", got)
	}
}

// TestConnectorRefusesInvisibleAgentNames: agent names follow the task-name
// rule, so an invisible filler that isn't a format character is refused too.
func TestConnectorRefusesInvisibleAgentNames(t *testing.T) {
	t.Parallel()
	octo := context.WithValue(context.Background(), mcpUserKey{}, &oauth.User{Login: "octo", ID: 1})
	for name, agent := range map[string]string{
		"hangul filler":     "builder\u31641",
		"braille blank":     "builder\u28001",
		"line separator":    "builder\u20281",
		"zero-width space":  "builder\u200b1",
		"control character": "builder\u00071",
	} {
		if _, err := agentName(octo, agent); err == nil {
			t.Errorf("%s: agent name %q was taken", name, agent)
		}
		if !notPlain(agent) {
			t.Errorf("%s: notPlain(%q) = false", name, agent)
		}
	}
	_, app := connectorApp(t, "write")
	var tool mcp.Tool
	for _, tl := range app.mcpTools(httptest.NewRequest("POST", "/mcp", nil)) {
		if tl.Name == "claim_task" {
			tool = tl
		}
	}
	b, _ := json.Marshal(map[string]any{"repo": "acme/app", "agent": "builder\u31641", "task": "fix-login", "paths": []string{"docs/a.md"}})
	if _, err := tool.Call(octo, b); err == nil {
		t.Fatal("a claim with an invisible filler in its agent name was taken")
	}
	if got := app.Router.Leases.Active("acme/app", time.Now()); len(got) != 0 {
		t.Fatalf("a refused claim was saved: %+v", got)
	}
	if got, err := agentName(octo, "créateur-1 🚀"); err != nil || got != "octo/créateur-1 🚀" {
		t.Fatalf("plain agent name: %q, %v", got, err)
	}
}

// claim_task refuses task names with control, format or invisible filler
// characters before anything is recorded; ordinary names pass.
func TestConnectorClaimRefusesInvisibleTaskNames(t *testing.T) {
	t.Parallel()

	octo := context.WithValue(context.Background(), mcpUserKey{}, &oauth.User{Login: "octo", ID: 1})
	_, app := connectorApp(t, "write")
	var tool mcp.Tool
	for _, tl := range app.mcpTools(httptest.NewRequest("POST", "/mcp", nil)) {
		if tl.Name == "claim_task" {
			tool = tl
		}
	}
	for name, task := range map[string]string{
		"zero-width space": "fix\u200blogin",
		"hangul filler":    "fix\u3164login",
		"halfwidth filler": "fix\uffa0login",
		"choseong filler":  "fix\u115flogin",
		"jungseong filler": "fix\u1160login",
		"newline":          "fix\nlogin",
	} {
		b, _ := json.Marshal(map[string]any{"repo": "acme/app", "agent": "odd-1", "task": task, "paths": []string{"docs/a.md"}})
		if _, err := tool.Call(octo, b); err == nil || err.Error() != route.PlainTextRule {
			t.Errorf("%s: %v, want the plain text rule", name, err)
		}
	}
	if got := app.Router.Leases.Active("acme/app", time.Now()); len(got) != 0 {
		t.Fatalf("a refused claim was saved: %+v", got)
	}
	if seen, _ := app.SeenAgents.Store.AgentsSeen(context.Background(), "acme/app"); len(seen) != 0 {
		t.Fatalf("a refused claim's agent was seen: %+v", seen)
	}
	if _, err := tool.Call(octo, json.RawMessage(`{"repo":"acme/app","agent":"odd-1","task":"corriger l'accès 🚀","paths":["docs/a.md"]}`)); err != nil {
		t.Fatal(err)
	}
}
