package web

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/oauth"
	"github.com/mergepace/mergepace/internal/route"
	"github.com/mergepace/mergepace/internal/usage"
)

func TestLauncherAgentTokens(t *testing.T) {
	t.Parallel()

	app, u, db := launcherServer(t)
	own, _, _ := listed(t, app)(app.Tokens.Make("acme/app", "octo", time.Now()))
	other, _, _ := listed(t, app)(app.Tokens.Make("acme/other", "octo", time.Now()))
	db.saved["l-1"] = sealedLauncher(t, app, "l-1", "acme/app")

	// Its own repository's list: yes, with or without ?repo=.
	for _, q := range []string{"?repo=acme/app", ""} {
		code, body := call(t, "GET", u+q, own, "")
		if code != http.StatusOK || !strings.Contains(body, `"l-1"`) {
			t.Fatalf("own list %q: %d %s", q, code, body)
		}
	}
	// Anything else: 403.
	for name, c := range map[string]struct{ method, url, token, body string }{
		"add":            {"POST", u, own, `{"repo":"acme/app","kind":"made","role":"builder","url":"` + fakeURL + `"}`},
		"remove":         {"DELETE", u + "/l-1?repo=acme/app", own, ""},
		"pause":          {"POST", u + "/l-1/pause", own, `{"repo":"acme/app"}`},
		"resume":         {"POST", u + "/l-1/resume", own, `{"repo":"acme/app"}`},
		"other's list":   {"GET", u + "?repo=acme/app", other, ""},
		"other's remove": {"DELETE", u + "/l-1?repo=acme/app", other, ""},
	} {
		code, body := call(t, c.method, c.url, c.token, c.body)
		if code != http.StatusForbidden {
			t.Errorf("%s: %d %s, want 403", name, code, body)
		}
		if c.token == own && !strings.Contains(body, "server-wide access key") {
			t.Errorf("%s: %s, want the admin-only message", name, body)
		}
	}
	if len(db.saved) != 1 || db.saved["l-1"].Paused || len(launcherEvents(app)) != 0 {
		t.Fatalf("an access key changed something: %+v", db.saved)
	}
	// No token at all: 401.
	if code, _ := call(t, "GET", u+"?repo=acme/app", "", ""); code != http.StatusUnauthorized {
		t.Fatalf("no token: %d", code)
	}
}

func TestAgentTierFromItsStart(t *testing.T) {
	t.Parallel()

	app, _, db := launcherServer(t)
	l := sealedLauncher(t, app, "l-1", "acme/app")
	l.Tier = "light"
	db.saved["l-1"] = l
	db.starts = append(db.starts, launcher.Start{ID: "s-7f3c01a9", Repo: "acme/app", LauncherID: "l-1"})
	ctx := context.Background()
	if got := route.MaxTierFrom(app.withAgentTier(ctx, "acme/app", "builder-a-s-7f3c01a9")); got != "light" {
		t.Fatalf("started by a light launcher: %q", got)
	}
	// Cached: a later change of the launcher's tier is for new starts.
	l.Tier = "strong"
	db.saved["l-1"] = l
	if got := route.MaxTierFrom(app.withAgentTier(ctx, "acme/app", "builder-a-s-7f3c01a9")); got != "light" {
		t.Fatalf("cached tier: %q", got)
	}
	for _, agent := range []string{"builder-a", "builder-a-s-0000ffff"} {
		if got := route.MaxTierFrom(app.withAgentTier(ctx, "acme/app", agent)); got != "" {
			t.Fatalf("%s: tier %q, want none", agent, got)
		}
	}
}

// #909: start_info through the connector keeps the session's account ID
// with the start from its first call, not only its login.
func TestStartInfoKeepsTheAccount(t *testing.T) {
	t.Parallel()

	_, app, db, ask := startInfoApp(t)
	app.Launch.Store = idStartsDB{db}
	db.saved["l-1"] = launcher.Launcher{ID: "l-1", Repo: "acme/app", RunsAs: "octo", RunsAsID: 1}
	ch := handledCallIns(app)
	octo := context.WithValue(context.Background(), mcpUserKey{}, &oauth.User{Login: "octo", ID: 1})
	if _, err := ask(octo, `{"start_id":"s-00000000b1"}`); err != nil {
		t.Fatal(err)
	}
	waitCallIn(t, ch, "acme/app s-00000000b1")
	if st := db.start("acme/app", "s-00000000b1"); st.MCPLogin != "octo" || st.MCPID != 1 {
		t.Fatalf("after start_info: %+v, want octo, account 1", st)
	}
}

// #909: a start that kept its login without the account ID (a call-in
// that didn't know it) gets the ID from the same login's report_usage
// over the connector. Then the renamed account keeps the run, and the old
// login's new owner doesn't get it. On a launcher that keeps its runs_as
// account's ID, such a start is that account's, by ID (#1140): another
// account with the login is refused, whoever renamed. A start key reports
// for its own start against the start's account, not its login.
func TestReportUsageAddsTheAccount(t *testing.T) {
	t.Parallel()

	_, app := connectorApp(t, "write")
	db := &fakeLaunchers{saved: map[string]launcher.Launcher{}}
	app.Launch.Store = idLaunchers{db}
	app.Usage = &fakeUsage{ids: map[string]bool{}}
	now := time.Now()
	app.Now = func() time.Time { return now }
	db.saved["l-old"] = launcher.Launcher{ID: "l-old", Repo: "acme/app", RunsAs: "octo"}
	db.saved["l-5"] = launcher.Launcher{ID: "l-5", Repo: "acme/app", RunsAs: "octo", RunsAsID: 5}
	db.starts = []launcher.Start{
		{ID: "s-0000aaaa11", Repo: "acme/app", LauncherID: "l-old", At: now.Add(-time.Hour), CalledIn: now, MCPLogin: "octo"},
		{ID: "s-0000bbbb22", Repo: "acme/app", LauncherID: "l-5", At: now.Add(-time.Hour), CalledIn: now, MCPLogin: "octo"},
		{ID: "s-0000cccc33", Repo: "acme/app", LauncherID: "l-old", At: now.Add(-time.Hour), CalledIn: now, MCPLogin: "octo", MCPID: 1},
	}
	as := func(login string, id int64) context.Context {
		return context.WithValue(context.Background(), mcpUserKey{}, &oauth.User{Login: login, ID: id})
	}
	n := 0
	report := func(ctx context.Context, start string, from usageFrom, want bool) {
		t.Helper()
		n++
		rep := usage.Report{Repo: "acme/app", ReportID: fmt.Sprintf("r%d", n), StartID: start, Tokens: usage.Tokens{Read: new(int64(1))}}
		code, out := app.takeUsage(ctx, rep, from, now)
		if want && code >= 400 {
			t.Fatalf("%+v's report for %s: %d %s, want it taken", from, start, code, out)
		}
		if !want && code != http.StatusForbidden {
			t.Fatalf("%+v's report for %s: %d %s, want it refused", from, start, code, out)
		}
	}

	report(as("octo", 1), "s-0000aaaa11", usageFrom{login: "octo", mcp: true}, true)
	if st := db.start("acme/app", "s-0000aaaa11"); st.MCPLogin != "octo" || st.MCPID != 1 {
		t.Fatalf("after the report: %+v, want octo, account 1", st)
	}
	report(as("octocat", 1), "s-0000aaaa11", usageFrom{login: "octocat", mcp: true}, true)
	report(context.Background(), "s-0000aaaa11", usageFrom{login: "octocat", id: 1}, true)
	report(as("octo", 2), "s-0000aaaa11", usageFrom{login: "octo", mcp: true}, false)

	// runs_as is account 5: the login's other accounts are refused (the
	// old login's new owner after a rename), and nothing is tied; account
	// 5 is taken, under any login, and ties the start.
	report(as("octo", 1), "s-0000bbbb22", usageFrom{login: "octo", mcp: true}, false)
	report(context.Background(), "s-0000bbbb22", usageFrom{login: "octo", id: 9}, false)
	report(context.Background(), "s-0000bbbb22", usageFrom{login: "octo"}, false)
	if st := db.start("acme/app", "s-0000bbbb22"); st.MCPID != 0 {
		t.Fatalf("a refused report tied the start: %+v", st)
	}
	report(as("octo", 5), "s-0000bbbb22", usageFrom{login: "octo", mcp: true}, true)
	if st := db.start("acme/app", "s-0000bbbb22"); st.MCPLogin != "octo" || st.MCPID != 5 {
		t.Fatalf("after the runs_as account's report: %+v, want octo, account 5", st)
	}

	// A start key: the start's account, renamed or not; not the old
	// login's new owner, nor a key whose maker isn't known.
	report(context.Background(), "s-0000cccc33", usageFrom{start: "s-0000cccc33", login: "octocat", id: 1}, true)
	report(context.Background(), "s-0000cccc33", usageFrom{start: "s-0000cccc33", login: "octo", id: 2}, false)
	report(context.Background(), "s-0000cccc33", usageFrom{start: "s-0000cccc33", login: "octo"}, false)
}

// launcherAccount for a launcher saved without runs_as's account ID
// (#1173): a store that can't check every start, GitHub not answering
// and the store not answering each give runsAsUnread (fail closed), asked
// again after runsAsRetry; a disputed login is remembered for runsAsTTL.
func TestLauncherAccountFailsClosed(t *testing.T) {
	t.Parallel()

	_, app := connectorApp(t, "write")
	gh, client := newAccountsHost(t)
	app.GitHub = client
	now := time.Now()
	app.Now = func() time.Time { return now }
	db := &fakeLaunchers{saved: map[string]launcher.Launcher{}}
	l := launcher.Launcher{ID: "l-old", Repo: "acme/app", RunsAs: "octo"}
	db.saved[l.ID] = l
	gh.set("octo", 2, false)

	// A store that can only list recent starts: the start that shows the
	// login changed hands could be past the list.
	app.Launch.Store = plainLaunchers{db}
	if got := app.launcherAccount(context.Background(), l); got != runsAsUnread {
		t.Fatalf("without a full check: %d, want runsAsUnread", got)
	}
	reads := gh.reads.Load()
	app.launcherAccount(context.Background(), l)
	if gh.reads.Load() != reads {
		t.Fatal("asked GitHub again before runsAsRetry")
	}

	// The store doesn't answer: unread, and not logged as a failure.
	app.Launch.Store = db
	db.down = true
	now = now.Add(runsAsRetry)
	if got := app.launcherAccount(context.Background(), l); got != runsAsUnread {
		t.Fatalf("store down: %d, want runsAsUnread", got)
	}
	db.down = false

	// GitHub doesn't answer: unread, asked again after runsAsRetry.
	gh.set("octo", 2, true)
	now = now.Add(runsAsRetry)
	if got := app.launcherAccount(context.Background(), l); got != runsAsUnread {
		t.Fatalf("GitHub down: %d, want runsAsUnread", got)
	}
	gh.set("octo", 2, false)
	now = now.Add(runsAsRetry)
	if got := app.launcherAccount(context.Background(), l); got != 2 {
		t.Fatalf("GitHub back: %d, want 2", got)
	}

	// The login went to another account than the runs called in as:
	// disputed, and not asked again until runsAsTTL.
	d := launcher.Launcher{ID: "l-sold", Repo: "acme/app", RunsAs: "sold"}
	db.saved[d.ID] = d
	db.starts = append(db.starts, launcher.Start{ID: "s-0000aaaa11", Repo: "acme/app", LauncherID: d.ID, At: now, CalledIn: now, MCPLogin: "sold", MCPID: 3})
	gh.set("sold", 9, false)
	if got := app.launcherAccount(context.Background(), d); got != runsAsDisputed {
		t.Fatalf("login changed hands: %d, want runsAsDisputed", got)
	}
	reads = gh.reads.Load()
	now = now.Add(runsAsRetry)
	if got := app.launcherAccount(context.Background(), d); got != runsAsDisputed || gh.reads.Load() != reads {
		t.Fatalf("after runsAsRetry: %d, %d reads; want runsAsDisputed, remembered", got, gh.reads.Load()-reads)
	}
	now = now.Add(runsAsTTL)
	if got := app.launcherAccount(context.Background(), d); got != runsAsDisputed || gh.reads.Load() != reads+1 {
		t.Fatalf("after runsAsTTL: %d, %d reads; want runsAsDisputed, read again", got, gh.reads.Load()-reads)
	}
}

// #2948: startAccount reads the start_info account only when asked to,
// and only a well-formed connector account.
func TestStartAccount(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		st    launcher.Start
		bound bool
		want  int64
	}{
		{launcher.Start{MCPID: 5, BoundTo: "account:6"}, true, 5},
		{launcher.Start{BoundTo: "account:6"}, true, 6},
		{launcher.Start{BoundTo: "account:6"}, false, 0},
		{launcher.Start{BoundTo: "token:abc"}, true, 0},
		{launcher.Start{BoundTo: "account:0"}, true, 0},
		{launcher.Start{BoundTo: "account:-3"}, true, 0},
		{launcher.Start{BoundTo: "account:06"}, true, 0},
		{launcher.Start{}, true, 0},
	} {
		if got := startAccount(c.st, c.bound); got != c.want {
			t.Errorf("startAccount(%+v, %v) = %d, want %d", c.st, c.bound, got, c.want)
		}
	}
}
