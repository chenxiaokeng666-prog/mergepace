package web

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/usage"
)

// runsAsLaunchers is idLaunchers that saves a backfilled runs_as account
// ID as the store does (RunsAsIDSetter).
type runsAsLaunchers struct{ idLaunchers }

func (f runsAsLaunchers) SetLauncherRunsAsID(_ context.Context, repo, id, login string, accountID int64) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, ok := f.saved[id]
	if !ok || !strings.EqualFold(l.Repo, repo) || l.RunsAsID != 0 || l.RunsAs == "" || !strings.EqualFold(l.RunsAs, login) {
		return false, nil
	}
	l.RunsAsID = accountID
	f.saved[id] = l
	return true, nil
}

func (f runsAsLaunchers) runsAsID(id string) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.saved[id].RunsAsID
}

// accountsHost is a fake GitHub that answers /users/<login> from ids
// (a login it doesn't have is 404); a login in down answers 502. It
// counts the reads.
type accountsHost struct {
	mu    sync.Mutex
	ids   map[string]int64
	down  map[string]bool
	reads atomic.Int64
}

func (h *accountsHost) set(login string, id int64, down bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ids[login], h.down[login] = id, down
}

func newAccountsHost(t *testing.T) (*accountsHost, *github.Client) {
	t.Helper()
	h := &accountsHost{ids: map[string]int64{}, down: map[string]bool{}}
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		login, ok := strings.CutPrefix(r.URL.Path, "/users/")
		if !ok {
			http.NotFound(w, r)
			return
		}
		h.reads.Add(1)
		h.mu.Lock()
		id, down := h.ids[login], h.down[login]
		h.mu.Unlock()
		switch {
		case down:
			http.Error(w, "oops", http.StatusBadGateway)
		case id == 0:
			http.NotFound(w, r)
		default:
			fmt.Fprintf(w, `{"login":%q,"id":%d}`, login, id)
		}
	}))
	t.Cleanup(srv.Close)
	return h, &github.Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
}

// A launcher saved before launchers kept runs_as's account ID (#909) gets
// it from GitHub on first use, saved: the renamed account keeps the
// launcher's runs, and whoever takes the old login doesn't. While GitHub
// can't be read, nobody may report (fail closed); while it has no account
// with the login, logins are compared (nobody can sign in as it).
func TestRunsAsBackfill(t *testing.T) {
	t.Parallel()

	_, app := connectorApp(t, "write")
	gh, client := newAccountsHost(t)
	app.GitHub = client
	db := runsAsLaunchers{idLaunchers{&fakeLaunchers{saved: map[string]launcher.Launcher{}}}}
	app.Launch.Store = db
	app.Usage = &fakeUsage{ids: map[string]bool{}}
	now := time.Now()
	app.Now = func() time.Time { return now }
	db.saved["l-old"] = launcher.Launcher{ID: "l-old", Repo: "acme/app", RunsAs: "octo"}
	db.saved["l-flaky"] = launcher.Launcher{ID: "l-flaky", Repo: "acme/app", RunsAs: "flaky"}
	db.saved["l-ghost"] = launcher.Launcher{ID: "l-ghost", Repo: "acme/app", RunsAs: "ghost"}
	db.starts = []launcher.Start{
		sentStart("acme/app", "s-0000aaaa11", "l-old", now.Add(-time.Hour)),
		sentStart("acme/app", "s-0000bbbb22", "l-flaky", now.Add(-time.Hour)),
		sentStart("acme/app", "s-0000cccc33", "l-ghost", now.Add(-time.Hour)),
	}
	gh.set("octo", 2, false)
	gh.set("flaky", 4, true)
	n := 0
	report := func(start string, from usageFrom, want int) {
		t.Helper()
		n++
		rep := usage.Report{Repo: "acme/app", ReportID: fmt.Sprintf("r%d", n), StartID: start, Tokens: usage.Tokens{Read: new(int64(1))}}
		code, out := app.takeUsage(context.Background(), rep, from, now)
		if want == http.StatusOK && code >= 400 || want != http.StatusOK && code != want {
			t.Fatalf("%s's report for %s (%+v): %d %s, want %d", from.login, start, from, code, out, want)
		}
	}

	report("s-0000aaaa11", usageFrom{login: "octo", id: 2}, http.StatusOK)
	if got := db.runsAsID("l-old"); got != 2 {
		t.Fatalf("saved runs_as account %d, want 2 read from GitHub", got)
	}
	report("s-0000aaaa11", usageFrom{login: "octo", id: 2}, http.StatusOK)
	if got := gh.reads.Load(); got != 1 {
		t.Fatalf("GitHub read %d times, want once: the ID is saved", got)
	}
	// octo renames to octocat, and someone else takes "octo".
	gh.set("octo", 3, false)
	gh.set("octocat", 2, false)
	report("s-0000aaaa11", usageFrom{login: "octocat", id: 2}, http.StatusOK)
	report("s-0000aaaa11", usageFrom{login: "octo", id: 3}, http.StatusForbidden)
	report("s-0000aaaa11", usageFrom{login: "octo"}, http.StatusForbidden) // account not known: fail closed

	// GitHub can't be read: nobody, not even the login, until it can.
	report("s-0000bbbb22", usageFrom{login: "flaky", id: 4}, http.StatusServiceUnavailable)
	if got := db.runsAsID("l-flaky"); got != 0 {
		t.Fatalf("saved %d while GitHub couldn't be read", got)
	}
	gh.set("flaky", 4, false)
	report("s-0000bbbb22", usageFrom{login: "flaky", id: 4}, http.StatusServiceUnavailable) // remembered for runsAsRetry
	now = now.Add(runsAsRetry)
	report("s-0000bbbb22", usageFrom{login: "flaky", id: 4}, http.StatusOK)
	if got := db.runsAsID("l-flaky"); got != 4 {
		t.Fatalf("saved %d once GitHub answered, want 4", got)
	}

	// GitHub has no account called ghost (renamed before its ID was
	// kept): nobody can sign in as it, so logins are compared, and
	// whoever takes the login later is read then.
	report("s-0000cccc33", usageFrom{login: "ghost", id: 5}, http.StatusOK)
	if got := db.runsAsID("l-ghost"); got != 0 {
		t.Fatalf("saved %d for a login GitHub doesn't know", got)
	}
	gh.set("ghost", 6, false)
	now = now.Add(runsAsRetry)
	report("s-0000cccc33", usageFrom{login: "ghost", id: 6}, http.StatusOK)
	if got := db.runsAsID("l-ghost"); got != 6 {
		t.Fatalf("saved %d once the login is someone's, want 6", got)
	}
}

// #1159: a launcher saved without runs_as's account ID whose login
// changed hands before its first use (its earlier runs called in as
// account 3, GitHub gives the login to account 9 now) isn't backfilled:
// nobody may report for its starts, the new holder included (fail
// closed). Its starts keeping the account GitHub gives are backfilled.
func TestRunsAsBackfillLoginChangedHands(t *testing.T) {
	t.Parallel()

	_, app := connectorApp(t, "write")
	gh, client := newAccountsHost(t)
	app.GitHub = client
	db := runsAsLaunchers{idLaunchers{&fakeLaunchers{saved: map[string]launcher.Launcher{}}}}
	app.Launch.Store = db
	app.Usage = &fakeUsage{ids: map[string]bool{}}
	now := time.Now()
	app.Now = func() time.Time { return now }
	db.saved["l-sold"] = launcher.Launcher{ID: "l-sold", Repo: "acme/app", RunsAs: "sold"}
	db.saved["l-same"] = launcher.Launcher{ID: "l-same", Repo: "acme/app", RunsAs: "same"}
	early := now.Add(-20 * 24 * time.Hour)
	db.starts = []launcher.Start{
		{ID: "s-0000aaaa11", Repo: "acme/app", LauncherID: "l-sold", At: early, CalledIn: early, MCPLogin: "sold", MCPID: 3},
		sentStart("acme/app", "s-0000bbbb22", "l-sold", now.Add(-time.Hour)),
		{ID: "s-0000cccc33", Repo: "acme/app", LauncherID: "l-same", At: early, CalledIn: early, MCPLogin: "same", MCPID: 5},
		sentStart("acme/app", "s-0000dddd44", "l-same", now.Add(-time.Hour)),
	}
	gh.set("sold", 9, false)
	gh.set("same", 5, false)
	n := 0
	report := func(start string, from usageFrom, want int) {
		t.Helper()
		n++
		rep := usage.Report{Repo: "acme/app", ReportID: fmt.Sprintf("r%d", n), StartID: start, Tokens: usage.Tokens{Read: new(int64(1))}}
		code, out := app.takeUsage(context.Background(), rep, from, now)
		if want == http.StatusOK && code >= 400 || want != http.StatusOK && code != want {
			t.Fatalf("%s's report for %s (%+v): %d %s, want %d", from.login, start, from, code, out, want)
		}
		if want == http.StatusForbidden && !strings.Contains(out, "adds it again") {
			t.Fatalf("refusal doesn't say what to do: %s", out)
		}
	}

	report("s-0000bbbb22", usageFrom{login: "sold", id: 9}, http.StatusForbidden)
	report("s-0000bbbb22", usageFrom{login: "sold", id: 3}, http.StatusForbidden)
	report("s-0000bbbb22", usageFrom{login: "sold"}, http.StatusForbidden)
	if got := db.runsAsID("l-sold"); got != 0 {
		t.Fatalf("saved account %d for a login that changed hands", got)
	}
	// Asked again later: still refused, still not saved.
	now = now.Add(runsAsRetry)
	report("s-0000bbbb22", usageFrom{login: "sold", id: 9}, http.StatusForbidden)
	if got := db.runsAsID("l-sold"); got != 0 {
		t.Fatalf("saved account %d for a login that changed hands", got)
	}

	report("s-0000dddd44", usageFrom{login: "same", id: 5}, http.StatusOK)
	if got := db.runsAsID("l-same"); got != 5 {
		t.Fatalf("saved account %d, want 5", got)
	}
}

// A launcher with several roles saved without runs_as's account ID is
// matched by that account once read; while it can't be read it is matched
// by login, so its runs stay held to their starts (stricter).
func TestRunsAsBackfillMultiRole(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name  string
		down  bool
		login string
		id    int64
		want  bool
	}{
		{"read: the account", false, "octocat", 2, true},
		{"read: the old login's new owner", false, "octo", 3, false},
		{"read: login, account not known", false, "octo", 0, true},
		{"unread: the login", true, "octo", 3, true},
		{"unread: another login", true, "octocat", 2, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, app := connectorApp(t, "write")
			gh, client := newAccountsHost(t)
			app.GitHub = client
			gh.set("octo", 2, c.down)
			db := runsAsLaunchers{idLaunchers{&fakeLaunchers{saved: map[string]launcher.Launcher{}}}}
			app.Launch.Store = db
			db.saved["l-multi"] = launcher.Launcher{ID: "l-multi", Repo: "acme/app", RunsAs: "octo",
				Role: launcher.RoleBuilder, Roles: []launcher.Role{launcher.RoleBuilder, launcher.RoleReviewer}}
			got, err := app.multiRoleLaunchers(context.Background(), "acme/app", c.login, c.id)
			if err != nil {
				t.Fatal(err)
			}
			if (len(got) == 1 && got[0] == "l-multi") != c.want {
				t.Fatalf("%s (account %d) matched %v, want l-multi: %v", c.login, c.id, got, c.want)
			}
		})
	}
}

// Connector call-ins and report_usage on starts of a launcher saved
// without runs_as's account ID (#909): once read, the account decides
// whom a call-in ties the start to; while it can't be read, a call-in
// still marks the start called in but ties it to nobody, and report_usage
// doesn't add the caller's account ID to the start (fail closed).
func TestRunsAsBackfillCallIn(t *testing.T) {
	t.Parallel()

	_, app := connectorApp(t, "write")
	gh, client := newAccountsHost(t)
	app.GitHub = client
	db := runsAsLaunchers{idLaunchers{&fakeLaunchers{saved: map[string]launcher.Launcher{}}}}
	app.Launch.Store = db
	app.Usage = &fakeUsage{ids: map[string]bool{}}
	now := time.Now()
	app.Now = func() time.Time { return now }
	db.saved["l-old"] = launcher.Launcher{ID: "l-old", Repo: "acme/app", RunsAs: "octo"}
	db.saved["l-flaky"] = launcher.Launcher{ID: "l-flaky", Repo: "acme/app", RunsAs: "flaky"}
	db.starts = []launcher.Start{
		sentStart("acme/app", "s-0000aaaa11", "l-old", now.Add(-time.Hour)),
		sentStart("acme/app", "s-0000bbbb22", "l-old", now.Add(-time.Hour)),
		sentStart("acme/app", "s-0000cccc33", "l-flaky", now.Add(-time.Hour)),
		// Tied to its login before IDs were kept (start_info over the API).
		{ID: "s-0000dddd44", Repo: "acme/app", LauncherID: "l-flaky", Role: launcher.RoleBuilder, At: now.Add(-time.Hour), Result: launcher.ResultSent, CalledIn: now.Add(-time.Minute), MCPLogin: "flaky"},
		sentStart("acme/app", "s-0000eeee55", "l-flaky", now.Add(-time.Hour)),
	}
	gh.set("octo", 2, false)
	gh.set("flaky", 4, true)
	call := func(start, login string, id int64) {
		t.Helper()
		app.saveCallIn(callIn{repo: "acme/app", startID: start, at: now, login: login, id: id, mark: start + "\x00" + login})
	}
	owner := func(start, wantLogin string, wantID int64) {
		t.Helper()
		st := db.start("acme/app", start)
		if st.CalledIn.IsZero() || st.MCPLogin != wantLogin || st.MCPID != wantID {
			t.Fatalf("start %s: called in %v, login %q, account %d; want called in, login %q, account %d", start, st.CalledIn, st.MCPLogin, st.MCPID, wantLogin, wantID)
		}
	}

	// (a) The account is read on the first call-in and ties the start.
	call("s-0000aaaa11", "octo", 2)
	owner("s-0000aaaa11", "octo", 2)
	if got := db.runsAsID("l-old"); got != 2 {
		t.Fatalf("saved runs_as account %d, want 2", got)
	}
	// octo renames to octocat, and someone else takes "octo": the new
	// owner's call-in is ignored (#2062); the renamed account's marks
	// and ties it.
	gh.set("octo", 3, false)
	gh.set("octocat", 2, false)
	call("s-0000bbbb22", "octo", 3)
	if st := db.start("acme/app", "s-0000bbbb22"); !st.CalledIn.IsZero() {
		t.Fatalf("another account with the old login marked the start: %+v", st)
	}
	call("s-0000bbbb22", "octocat", 2)
	owner("s-0000bbbb22", "octocat", 2)

	// (b) GitHub can't be read: the matching login's call-in marks the
	// start called in, without a login.
	call("s-0000cccc33", "flaky", 4)
	owner("s-0000cccc33", "", 0)
	if got := db.runsAsID("l-flaky"); got != 0 {
		t.Fatalf("saved %d while GitHub couldn't be read", got)
	}
	// Another login's call-in meanwhile isn't marked, and is tried again
	// on its next call.
	otherMark := "s-0000eeee55 other 9"
	app.Launch.callIns.first("acme/app", otherMark)
	app.saveCallIn(callIn{repo: "acme/app", startID: "s-0000eeee55", at: now, login: "other", id: 9, mark: otherMark})
	if st := db.start("acme/app", "s-0000eeee55"); !st.CalledIn.IsZero() {
		t.Fatalf("another login marked the start while GitHub couldn't be read: %+v", st)
	}
	if !app.Launch.callIns.first("acme/app", otherMark) {
		t.Fatal("another login's call-in during the outage isn't tried again on its next call")
	}

	// (c) report_usage over the connector on a start tied to the login
	// without an account ID: while the launcher's account can't be read,
	// whose run it is can't be told, so the report waits (fail closed,
	// #1140) and the ID isn't added.
	n := 0
	report := func(from usageFrom, want int) {
		t.Helper()
		n++
		rep := usage.Report{Repo: "acme/app", ReportID: fmt.Sprintf("r%d", n), StartID: "s-0000dddd44", Tokens: usage.Tokens{Read: new(int64(1))}}
		code, out := app.takeUsage(context.Background(), rep, from, now)
		if (want < 400 && code >= 400) || (want >= 400 && code != want) {
			t.Fatalf("%+v's report: %d %s, want %d", from, code, out, want)
		}
	}
	report(usageFrom{login: "flaky", id: 4, mcp: true}, http.StatusServiceUnavailable)
	owner("s-0000dddd44", "flaky", 0)
	// Once it can be read, another account with the login is refused and
	// adds nothing; the launcher's account is taken and adds its ID.
	gh.set("flaky", 4, false)
	now = now.Add(runsAsRetry)
	report(usageFrom{login: "flaky", id: 5, mcp: true}, http.StatusForbidden)
	owner("s-0000dddd44", "flaky", 0)
	report(usageFrom{login: "flaky", id: 4, mcp: true}, http.StatusAccepted)
	owner("s-0000dddd44", "flaky", 4)

	// (d) Once GitHub can be read, another login's call-in is still
	// ignored, and the launcher's account marks and ties the start.
	call("s-0000eeee55", "other", 9)
	if st := db.start("acme/app", "s-0000eeee55"); !st.CalledIn.IsZero() {
		t.Fatalf("another login marked the start: %+v", st)
	}
	call("s-0000eeee55", "flaky", 4)
	owner("s-0000eeee55", "flaky", 4)
}

// #4613: while a launcher's runs_as account can't be read, or is disputed
// (the login changed hands before its first use), its starts aren't the
// caller's own by login: a start of it is refused, saying what to do, while
// the multi-role launcher of that login still holds the caller to its
// starts. Once read normally, the same start is allowed.
func TestRunsAsUnreadOrDisputedStartNotOwn(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name     string
		down     bool
		disputed bool
		want     string // "" allowed
	}{
		{"read", false, false, ""},
		{"unread", true, false, "can't read the account that launcher runs as"},
		{"disputed", false, true, "wasn't made by launcher l-multi"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			_, app := connectorApp(t, "write")
			gh, client := newAccountsHost(t)
			app.GitHub = client
			now := time.Now()
			app.Now = func() time.Time { return now }
			db := runsAsLaunchers{idLaunchers{&fakeLaunchers{saved: map[string]launcher.Launcher{}}}}
			app.Launch.Store = db
			db.saved["l-multi"] = launcher.Launcher{ID: "l-multi", Repo: "acme/app", RunsAs: "octo",
				Role: launcher.RoleBuilder, Roles: []launcher.Role{launcher.RoleBuilder, launcher.RoleReviewer}}
			db.saved["l-build"] = launcher.Launcher{ID: "l-build", Repo: "acme/app", RunsAs: "octo", Role: launcher.RoleBuilder}
			db.starts = []launcher.Start{sentStart("acme/app", "s-0000aaaa11", "l-build", now.Add(-time.Minute))}
			if c.disputed {
				// An earlier run of l-build called in as account 3; GitHub
				// gives the login to account 9 now.
				early := now.Add(-20 * 24 * time.Hour)
				db.starts = append(db.starts, launcher.Start{ID: "s-0000bbbb22", Repo: "acme/app", LauncherID: "l-build",
					At: early, CalledIn: early, MCPLogin: "octo", MCPID: 3})
			}
			gh.set("octo", 9, c.down)
			ctx := context.Background()
			msg, err := app.roleRefusal(ctx, "acme/app", "octo/b-s-0000aaaa11", "", "octo", useTake)
			if err != nil {
				t.Fatal(err)
			}
			if c.want == "" && msg != "" || c.want != "" && !strings.Contains(msg, c.want) {
				t.Fatalf("start of l-build: %q, want %q", msg, c.want)
			}
			if c.want != "" && !strings.Contains(msg, "release_claim") {
				t.Fatalf("refusal doesn't say what to do: %s", msg)
			}
			// Without a start ID the connector is still held to l-multi's starts.
			msg, err = app.roleRefusal(ctx, "acme/app", "octo/b1", "", "octo", useTake)
			if err != nil || !strings.Contains(msg, "runs launcher l-multi") {
				t.Fatalf("no start ID: %q %v, want refused naming l-multi", msg, err)
			}
		})
	}
}
