package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/ghapp"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/route"
	"github.com/mergepace/mergepace/internal/setupcheck"
	"github.com/mergepace/mergepace/internal/store"
)

// ci.rerun_failed_on_main in the repository's own .mergepace.yml turns the
// re-run on; anything else, or a read that failed, counts as off.
func TestRerunFailedOnMainFromRepositoryFile(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, file string
		found, on  bool
	}{
		{"on", config.RerunFailedOnMainLines, true, true},
		{"off", "ci:\n  rerun_failed_on_main: false\n", true, false},
		{"not a boolean", "ci:\n  rerun_failed_on_main: \"true\"\n", true, false},
		{"invalid", "ci: [rerun_failed_on_main: true\n", true, false},
		{"no file", "", false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			app, files, _, _, _ := startEventApp(t)
			files.set("h1", c.file, c.found)
			if got := app.RerunFailedOnMain(context.Background(), "acme/app"); got != c.on {
				t.Fatalf("RerunFailedOnMain: %v, want %v", got, c.on)
			}
		})
	}
}

func TestRerunFailedOnMainFailedReadIsOff(t *testing.T) {
	t.Parallel()
	app, files, _, _, clock := startEventApp(t)
	files.set("h1", config.RerunFailedOnMainLines, true)
	if !app.RerunFailedOnMain(context.Background(), "acme/app") {
		t.Fatal("on in the file: read as off")
	}
	// Past the time a read is kept, the code host is down: the older
	// answer doesn't count.
	*clock = clock.Add(statusIssueFresh + time.Minute)
	files.mu.Lock()
	files.down = true
	files.mu.Unlock()
	if app.RerunFailedOnMain(context.Background(), "acme/app") {
		t.Error("a failed read counted as on")
	}
	var none *Server
	if none.RerunFailedOnMain(context.Background(), "acme/app") {
		t.Error("no server counted as on")
	}
}

// rerunCopy is one server copy over db, as main.go wires it: Setup's notes
// in db, and the router telling it how each re-run of main went. on is
// ci.rerun_failed_on_main in the server's file.
func rerunCopy(t *testing.T, db *store.DB, on bool, clock func() time.Time) *Server {
	t.Helper()
	_, app, _ := mergeSite(t)
	app.Now = clock
	app.Setup = &setupcheck.Runner{Saved: db, Now: clock}
	cfg := app.Router.Config
	cfg.CI.RerunFailedOnMain = on
	app.Router = &route.Router{Src: app.Router.Src, Leases: app.Router.Leases, Config: cfg, Now: clock}
	app.Router.RerunRefused = app.RerunRefused
	return app
}

// #4307: a re-run of main's failed jobs that the code host refuses as not
// allowed is noted where every server copy and a restart read it: Setup
// shows the row (counted on the tab, with the link to accept the
// permission) on another copy and after a restart, and a re-run accepted
// later clears it. With the setting off, or never refused, no row.
func TestRerunRefusedRowOnEveryCopy(t *testing.T) {
	t.Parallel()
	url := sharedURL(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	clock := func() time.Time { return now }
	a := rerunCopy(t, openShared(t, url), true, clock)
	b := rerunCopy(t, openShared(t, url), true, clock)
	checked := []setupcheck.Row{{Key: setupcheck.KeyInstalled, State: setupcheck.Done, Title: "Installed"}}
	if err := openShared(t, url).SaveSetup(ctx, setupcheck.Result{Repo: "acme/app", Rows: checked, Checked: now}); err != nil {
		t.Fatal(err)
	}
	rowOn := func(s *Server) bool {
		t.Helper()
		_, ok := s.rerunRow(ctx, "acme/app")
		return ok
	}
	if rowOn(a) || rowOn(b) {
		t.Fatal("never refused: a row")
	}
	baseline, _ := b.setupTab(ctx, "acme/app")

	// Copy A's re-run is refused (as route.Router calls the hook on a 403).
	a.Router.RerunRefused(ctx, "acme/app", true, now)
	now = now.Add(time.Minute) // past copy B's last read
	if !rowOn(a) || !rowOn(b) {
		t.Fatalf("refused: row on A %v, on B %v; want both", rowOn(a), rowOn(b))
	}
	if n, _ := b.setupTab(ctx, "acme/app"); n != baseline+1 {
		t.Errorf("Setup tab on B: %d, want %d", n, baseline+1)
	}
	row, _ := b.rerunRow(ctx, "acme/app")
	if row.Title != "Re-running main's failed jobs isn't allowed" {
		t.Errorf("title %q", row.Title)
	}
	d := setupRows("https://github.com", "acme/app", "", []setupcheck.Row{row}, setupCan{}, nil)
	if len(d.Todo) != 1 || len(d.Todo[0].Links) != 1 || d.Todo[0].Links[0].Text != "Review on GitHub ↗" ||
		d.Todo[0].Links[0].Href != "https://github.com/settings/installations" || !d.Todo[0].Links[0].Primary {
		t.Fatalf("card: %+v", d.Todo)
	}

	// A restart: a new copy over the same database shows it at once.
	restarted := rerunCopy(t, openShared(t, url), true, clock)
	if !rowOn(restarted) {
		t.Fatal("after a restart: no row")
	}
	// The setting off: no row, though the refusal is noted.
	if rowOn(rerunCopy(t, openShared(t, url), false, clock)) {
		t.Fatal("setting off: a row")
	}

	// Copy B's next re-run is accepted: the row clears on every copy.
	now = now.Add(time.Hour)
	b.Router.RerunRefused(ctx, "acme/app", false, now)
	now = now.Add(time.Minute)
	if rowOn(a) || rowOn(b) || rowOn(restarted) {
		t.Fatalf("accepted since: row on A %v, B %v, restarted %v; want none", rowOn(a), rowOn(b), rowOn(restarted))
	}
}

// installApp is a server whose GitHub App answers acme/app's installation
// with page as its own page ("" answers 404: it can't be read).
func installPageApp(t *testing.T, page string) *Server {
	t.Helper()
	ghe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v3/repos/acme/app/installation" && page != "" {
			w.Write([]byte(`{"id":7,"permissions":{"metadata":"read"},"html_url":"` + page + `"}`))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(ghe.Close)
	return &Server{App: ghapp.New(1, testAppKey(t), ghe.URL+"/api/v3"), Now: time.Now}
}

// #4591: every link to where the install's permissions are accepted on
// Setup's cards goes to the install's own page as
// the code host gives it: an organization's repository's is on that
// organization's installations, a person's on their own. When it can't be
// read, the host's list of installations, as before.
func TestInstallLinksFollowTheOwner(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, c := range []struct{ name, page, want string }{
		{"organization", "https://ghe.example.com/organizations/acme/settings/installations/7", "https://ghe.example.com/organizations/acme/settings/installations/7"},
		{"person", "https://ghe.example.com/settings/installations/7", "https://ghe.example.com/settings/installations/7"},
		{"not read", "", "/settings/installations"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := installPageApp(t, c.page)
			want := c.want
			if c.page == "" {
				want = s.webBase() + c.want
			}
			l := s.installPage(ctx, "acme/app")
			if l.URL != want || l.Text != "Review on GitHub" {
				t.Fatalf("installPage: %+v, want %s", l, want)
			}
			rows := []setupcheck.Row{
				{Key: setupcheck.KeyRerun, State: setupcheck.Problem, Problem: setupcheck.ProblemRerunNotAllowed, Title: "Re-run"},
				{Key: setupcheck.KeyRequired, State: setupcheck.Problem, Problem: string(setupcheck.RequirePermission), Title: "Required"},
				{Key: setupcheck.KeyRequired, State: setupcheck.Problem, Problem: string(setupcheck.RequireChecksRefused), Title: "Refused"},
				{Key: setupcheck.KeyPostCheck, State: setupcheck.Problem, Problem: "checks_permission", Title: "Post"},
				{Key: setupcheck.KeyInstalled, State: setupcheck.Problem, Title: "Installed"},
			}
			for _, r := range rows {
				links := cardActions(s.webBase(), "acme/app", "", r, setupCan{Install: l})
				if len(links) == 0 || links[0].Href != want {
					t.Errorf("%s card: %+v, want %s first", r.Title, links, want)
				}
			}
			done := setupRows(s.webBase(), "acme/app", "", []setupcheck.Row{{Key: setupcheck.KeyInstalled, State: setupcheck.Done, Title: "Installed"}}, setupCan{Install: l}, nil)
			if len(done.Done) != 1 || done.Done[0].Href != want {
				t.Errorf("installed row: %+v, want %s", done.Done, want)
			}
			if got := s.allowLabelsLink(ctx, "acme/app"); got.Href != want {
				t.Errorf("labels link: %+v, want %s", got, want)
			}
		})
	}
}
