package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/github"
)

// bypassHost is a fake GitHub with acme/app's own ruleset (id 5, named
// after the merge check) whose bypass list starts as actors; a PUT is
// answered with status put (200 when 0) and, when it's taken, kept. kept,
// when set, is what GitHub keeps after the first PUT instead.
type bypassHost struct {
	mu     sync.Mutex
	actors string
	put    int
	kept   string
	// stuck: putting the old list back (the second PUT) fails too.
	stuck bool
	puts  int
}

func (h *bypassHost) app(t *testing.T) *Server {
	t.Helper()
	const ruleset = "/repos/acme/app/rulesets/5"
	host := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		defer h.mu.Unlock()
		if r.Method == http.MethodPut && r.URL.Path == ruleset {
			h.puts++
			if h.stuck && h.puts > 1 {
				http.Error(w, `{"message":"down"}`, http.StatusInternalServerError)
				return
			}
			if h.put != 0 {
				http.Error(w, `{"message":"no"}`, h.put)
				return
			}
			h.actors = `[{"actor_id":5,"actor_type":"RepositoryRole","bypass_mode":"pull_request"}]`
			if h.kept != "" && h.puts == 1 {
				h.actors = h.kept
			}
			io.WriteString(w, `{}`)
			return
		}
		githubtest.Routes{
			"/repos/acme/app/rulesets":                      `[{"id":5,"name":"` + CheckName + `","source_type":"Repository"}]`,
			"/repos/acme/app/collaborators/octo/permission": `{"permission":"admin","user":{"id":1}}`,
			"/repos/acme/app/collaborators/root/permission": `{"permission":"admin","user":{"id":2}}`,
			ruleset: `{"name":"` + CheckName + `","rules":[],"bypass_actors":` + h.actors + `}`,
		}.ServeHTTP(w, r)
	}))
	app, err := New(&github.Client{BaseURL: host.URL, HTTP: githubtest.HTTP(host)}, config.Default(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return app
}

// #4617: a new admin bypass is recorded once as a looser change, by the
// person who pressed the button, with before → after, so Recent activity
// and Report's changes show it; without sign-in it names "someone on the
// pages".
func TestAdminBypassRecordedAsLooser(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ who, want string }{{"octo", "octo"}, {"", "someone on the pages"}} {
		h := &bypassHost{actors: `[]`}
		app := h.app(t)
		if status, problem := app.addAdminBypass(context.Background(), "acme/app", c.who, bypassUnchanged); status != 0 {
			t.Fatalf("%q: got %d %q, want it added", c.who, status, problem)
		}
		got := kindEvents(app, events.SettingChanged)
		if len(got) != 1 {
			t.Fatalf("%q: %d setting_changed events, want 1: %+v", c.who, len(got), got)
		}
		looser, change := events.ParseSettingChanged(got[0].Detail)
		if !looser || got[0].Agent != c.want || change != "Admins can merge without Mergepace's check: no → yes, on pull requests only" {
			t.Errorf("%q: got looser %v, by %q, %q", c.who, looser, got[0].Agent, change)
		}
	}
}

// #4617: nothing changed, nothing recorded: admins already could, a wider
// bypass narrowed to pull requests (stricter), GitHub refused, or GitHub
// didn't keep it to pull requests and it was taken out again.
func TestAdminBypassUnchangedRecordsNothing(t *testing.T) {
	t.Parallel()
	const always = `[{"actor_id":5,"actor_type":"RepositoryRole","bypass_mode":"always"}]`
	for name, h := range map[string]*bypassHost{
		"already":  {actors: `[{"actor_id":5,"actor_type":"RepositoryRole","bypass_mode":"pull_request"}]`},
		"narrowed": {actors: always},
		"refused":  {actors: `[]`, put: http.StatusForbidden},
		"rejected": {actors: `[]`, put: http.StatusUnprocessableEntity},
		"undone":   {actors: `[]`, kept: always},
	} {
		app := h.app(t)
		status, problem := app.addAdminBypass(context.Background(), "acme/app", "octo", bypassUnchanged)
		wantOK := name == "already" || name == "narrowed"
		if (status == 0) != wantOK {
			t.Errorf("%s: got %d %q, want done %v", name, status, problem, wantOK)
		}
		if got := kindEvents(app, events.SettingChanged); len(got) != 0 {
			t.Errorf("%s: recorded %+v, want nothing", name, got)
		}
	}
}
