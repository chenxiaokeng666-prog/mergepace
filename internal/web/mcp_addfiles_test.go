package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/mcp"
	"github.com/mergepace/mergepace/internal/oauth"
	"github.com/mergepace/mergepace/internal/route"
)

// add_files adds free files to the caller's own claim and records them as a
// claim_paths_added event; another holder's claim looks missing, even to an
// admin, and paths and why are checked as claim_task's are (#2749).
func TestConnectorAddFiles(t *testing.T) {
	t.Parallel()

	for _, perm := range []string{"write", "admin"} {
		t.Run(perm, func(t *testing.T) {
			t.Parallel()
			_, app := connectorApp(t, perm)
			if app.Router.Events == nil {
				app.Router.Events = &events.Log{}
			}
			octo := context.WithValue(context.Background(), mcpUserKey{}, &oauth.User{Login: "octo", ID: 1})
			tools := map[string]mcp.Tool{}
			for _, tool := range app.mcpTools(httptest.NewRequest("POST", "/mcp", nil)) {
				tools[tool.Name] = tool
			}
			call := func(name string, args map[string]any) (map[string]any, error) {
				b, _ := json.Marshal(args)
				out, err := tools[name].Call(octo, b)
				if err != nil {
					return nil, err
				}
				j, _ := json.Marshal(out)
				var m map[string]any
				json.Unmarshal(j, &m)
				return m, nil
			}
			claim, err := call("claim_task", map[string]any{"repo": "acme/app", "agent": "b1", "task": "#30", "paths": []any{"docs/login.md"}})
			if err != nil {
				t.Fatal(err)
			}
			id, _ := claim["lease"].(map[string]any)["id"].(string)
			got, err := call("add_files", map[string]any{"lease_id": id, "paths": []any{"docs/login_test.md", "AGENTS.md"}, "why": "the test next to it"})
			if err != nil {
				t.Fatalf("add_files: %v", err)
			}
			if got["status"] != route.FilesNeedQuestion || fmt.Sprint(got["added"]) != "[docs/login_test.md]" ||
				fmt.Sprint(got["needs_question"]) != "[AGENTS.md]" || fmt.Sprint(got["paths"]) != "[docs/login.md docs/login_test.md]" || got["repo"] != "acme/app" {
				t.Fatalf("add_files answer: %v", got)
			}
			if l, _ := app.Router.Leases.Get(id, time.Now()); !slices.Equal(l.Paths, []string{"docs/login.md", "docs/login_test.md"}) {
				t.Fatalf("claim's paths %v", l.Paths)
			}
			var added []events.Event
			for _, e := range app.Events.Recent("acme/app", 50) {
				if e.Kind == events.ClaimPathsAdded {
					added = append(added, e)
				}
			}
			if len(added) != 1 || added[0].Task != "#30" || added[0].Agent != "octo/b1" || added[0].Paths != "docs/login_test.md" || added[0].Detail != "the test next to it" {
				t.Fatalf("claim_paths_added events: %+v", added)
			}
			// Refusals change nothing.
			for name, args := range map[string]map[string]any{
				"bad path":  {"lease_id": id, "paths": []any{"../x.go"}},
				"no paths":  {"lease_id": id, "paths": []any{}},
				"two lines": {"lease_id": id, "paths": []any{"docs/x.md"}, "why": "a\nb"},
			} {
				if _, err := call("add_files", args); err == nil {
					t.Errorf("%s: taken", name)
				}
			}
			// Another account's claim, and one made through octo's own
			// access key, look missing, even to an admin.
			for _, holder := range []string{"account:2", "token:abc"} {
				other, _ := app.Router.Leases.GrantBy("acme/app", "octo/b9", holder, "#31", []string{"web/a.go"}, time.Hour, time.Now())
				if _, err := call("add_files", map[string]any{"lease_id": other.ID, "paths": []any{"web/b.go"}}); err == nil || !strings.Contains(err.Error(), "No active claim of yours") {
					t.Errorf("%s's claim: %v, want it to look missing", holder, err)
				}
				if l, _ := app.Router.Leases.Get(other.ID, time.Now()); !slices.Equal(l.Paths, []string{"web/a.go"}) {
					t.Errorf("%s's claim changed: %v", holder, l.Paths)
				}
			}
			if l, _ := app.Router.Leases.Get(id, time.Now()); len(l.Paths) != 2 {
				t.Fatalf("a refusal changed the claim: %v", l.Paths)
			}
		})
	}
}

// add_files for the holder of the claim while GitHub's limit is used up
// (#3486): write access confirmed recently stands; otherwise the answer is
// the limit text, and access never confirmed (or confirmed as missing, or
// too long ago) is still refused.
func TestConnectorAddFilesGitHubLimited(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		perm string        // the answer kept under octo's key after the claim; "": none is kept
		age  time.Duration // how long before the call that answer was taken
		ok   bool
		want string // refusals: what the answer says
	}{
		{"confirmed write", "write", 0, true, ""},
		{"confirmed admin", "admin", 0, true, ""},
		{"never confirmed", "", 0, false, "limit"},
		{"confirmed read only", "read", 0, false, "No active claim"},
		{"confirmed none", "none", 0, false, "No active claim"},
		{"confirmed too long ago", "write", time.Hour, false, "limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, app := connectorApp(t, "write")
			// One fake host for the whole subtest, set before the claim. It
			// passes requests on to the app's own GitHub host until the
			// limit is switched on after the claim, so app.GitHub is never
			// replaced once the server may be reading it.
			var limited atomic.Bool
			orig := app.GitHub
			origURL, err := url.Parse(orig.BaseURL)
			if err != nil {
				t.Fatal(err)
			}
			fwd := httputil.NewSingleHostReverseProxy(origURL)
			fwd.Transport = orig.HTTP.Transport
			host := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !limited.Load() {
					fwd.ServeHTTP(w, r)
					return
				}
				w.Header().Set("X-RateLimit-Remaining", "0")
				w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(time.Now().Add(10*time.Minute).Unix(), 10))
				http.Error(w, `{"message":"API rate limit exceeded"}`, http.StatusForbidden)
			}))
			t.Cleanup(host.Close)
			app.GitHub = &github.Client{BaseURL: host.URL, HTTP: githubtest.HTTP(host), Log: orig.Log, RepoToken: orig.RepoToken}
			octo := context.WithValue(context.Background(), mcpUserKey{}, &oauth.User{Login: "octo", ID: 1})
			tools := map[string]mcp.Tool{}
			for _, tool := range app.mcpTools(httptest.NewRequest("POST", "/mcp", nil)) {
				tools[tool.Name] = tool
			}
			call := func(name string, args map[string]any) (map[string]any, error) {
				b, _ := json.Marshal(args)
				out, err := tools[name].Call(octo, b)
				if err != nil {
					return nil, err
				}
				j, _ := json.Marshal(out)
				var m map[string]any
				json.Unmarshal(j, &m)
				return m, nil
			}
			claim, err := call("claim_task", map[string]any{"repo": "acme/app", "agent": "b1", "task": "#30", "paths": []any{"docs/login.md"}})
			if err != nil {
				t.Fatal(err)
			}
			id, _ := claim["lease"].(map[string]any)["id"].(string)
			limited.Store(true)
			key := permKey("octo", 1, "acme/app", false)
			app.permMu.Lock()
			app.perms.Delete(key)
			if tc.perm != "" {
				// Worked out here, not when the table is built, so the
				// answer's age is the one the test names however long the
				// subtests waited to run.
				app.perms.Put(key, permEntry{perm: tc.perm, at: time.Now().Add(-tc.age)})
			}
			app.permMu.Unlock()
			got, err := call("add_files", map[string]any{"lease_id": id, "paths": []any{"docs/login_test.md"}})
			if tc.ok {
				if err != nil || fmt.Sprint(got["added"]) != "[docs/login_test.md]" {
					t.Fatalf("add_files: %v, %v; want the file added", got, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("add_files allowed without confirmed write access: %v", got)
			}
			if strings.Contains(err.Error(), "Couldn't check your access") || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("answer %q, want it to say %q", err, tc.want)
			}
			if l, _ := app.Router.Leases.Get(id, time.Now()); !slices.Equal(l.Paths, []string{"docs/login.md"}) {
				t.Errorf("a refusal changed the claim: %v", l.Paths)
			}
		})
	}
}
