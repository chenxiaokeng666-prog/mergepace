package web

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/levels"
	"github.com/mergepace/mergepace/internal/oauth"
	"github.com/mergepace/mergepace/internal/settings"
	"github.com/mergepace/mergepace/internal/store"
	"github.com/mergepace/mergepace/internal/usage"
)

// #796: a start's usage belongs to the connector account that called in
// for it, not to its login. Account 1 calls in as octo and renames itself
// octocat: it keeps reporting, over the connector or with a key it made.
// Account 2 takes the login octo and doesn't get the run. A start saved
// before IDs were kept still compares logins.
func TestStartUsageFollowsTheAccount(t *testing.T) {
	t.Parallel()

	_, app := connectorApp(t, "write")
	db := &fakeLaunchers{saved: map[string]launcher.Launcher{}}
	app.Launch.Store = idLaunchers{db}
	app.Usage = &fakeUsage{ids: map[string]bool{}}
	now := time.Now()
	app.Now = func() time.Time { return now }
	handled := handledCallIns(app)
	db.saved["l-1"] = launcher.Launcher{ID: "l-1", Repo: "acme/app", RunsAs: "octo"}
	db.starts = []launcher.Start{
		sentStart("acme/app", "s-0000aaaa11", "l-1", now.Add(-time.Hour)),
		sentStart("acme/app", "s-0000bbbb22", "l-1", now.Add(-time.Hour)),
		{ID: "s-0000cccc33", Repo: "acme/app", LauncherID: "l-1", At: now.Add(-time.Hour), CalledIn: now, MCPLogin: "octo"}, // saved before IDs
	}
	as, report := usageReporter(t, app, now)

	// Account 1's first report over the connector ties the start to it.
	report(as("octo", 1), "s-0000aaaa11", usageFrom{login: "octo", mcp: true}, true)
	if st := db.start("acme/app", "s-0000aaaa11"); st.MCPLogin != "octo" || st.MCPID != 1 {
		t.Fatalf("after the first report: %+v, want octo, account 1", st)
	}
	// Renamed: still its run, over the connector and with its key.
	report(as("octocat", 1), "s-0000aaaa11", usageFrom{login: "octocat", mcp: true}, true)
	report(context.Background(), "s-0000aaaa11", usageFrom{login: "octocat", id: 1}, true)
	// The new owner of the old login doesn't get it, nor does a key whose
	// maker isn't known (fail closed).
	report(as("octo", 2), "s-0000aaaa11", usageFrom{login: "octo", mcp: true}, false)
	report(context.Background(), "s-0000aaaa11", usageFrom{login: "octo", id: 2}, false)
	report(context.Background(), "s-0000aaaa11", usageFrom{login: "octo"}, false)

	// A call-in through start_info knows the login only; the same login's
	// next connector call adds its account ID.
	app.noteCallInBy("acme/app", "run-s-0000bbbb22", "octo")
	waitCallIn(t, handled, "acme/app s-0000bbbb22")
	if st := db.start("acme/app", "s-0000bbbb22"); st.MCPLogin != "octo" || st.MCPID != 0 {
		t.Fatalf("after start_info: %+v, want octo without an ID", st)
	}
	app.noteMCPCallIn(as("octo", 1), "acme/app", "octo/builder-s-0000bbbb22")
	waitCallIn(t, handled, "acme/app s-0000bbbb22")
	if st := db.start("acme/app", "s-0000bbbb22"); st.MCPID != 1 {
		t.Fatalf("after the connector call: %+v, want account 1", st)
	}
	report(as("octo", 2), "s-0000bbbb22", usageFrom{login: "octo", mcp: true}, false)

	// A start saved before IDs were kept compares logins.
	report(as("octo", 2), "s-0000cccc33", usageFrom{login: "octo", mcp: true}, true)
	report(as("octocat", 1), "s-0000cccc33", usageFrom{login: "octocat", mcp: true}, false)
}

// #796: a launcher's runs_as keeps its account ID. Account 1 (runs_as
// octo) renames itself octocat: its connector call-in still ties the start
// to it, and it still owns the usage of starts it hasn't called in for.
// Account 2 takes the login octo and gets neither. A launcher saved before
// IDs were kept still compares logins.
func TestRunsAsFollowsTheAccount(t *testing.T) {
	t.Parallel()

	_, app := connectorApp(t, "write")
	db := &fakeLaunchers{saved: map[string]launcher.Launcher{}}
	app.Launch.Store = idLaunchers{db}
	app.Usage = &fakeUsage{ids: map[string]bool{}}
	now := time.Now()
	app.Now = func() time.Time { return now }
	handled := handledCallIns(app)
	db.saved["l-1"] = launcher.Launcher{ID: "l-1", Repo: "acme/app", RunsAs: "octo", RunsAsID: 1}
	db.saved["l-old"] = launcher.Launcher{ID: "l-old", Repo: "acme/app", RunsAs: "octo"} // saved before IDs
	db.starts = []launcher.Start{
		sentStart("acme/app", "s-0000aaaa11", "l-1", now.Add(-time.Hour)),
		sentStart("acme/app", "s-0000bbbb22", "l-1", now.Add(-time.Hour)),
		sentStart("acme/app", "s-0000cccc33", "l-1", now.Add(-time.Hour)),
		sentStart("acme/app", "s-0000dddd44", "l-old", now.Add(-time.Hour)),
	}
	as, report := usageReporter(t, app, now)

	// The renamed account's call-in ties the start to it.
	app.noteMCPCallIn(as("octocat", 1), "acme/app", "octocat/builder-s-0000aaaa11")
	waitCallIn(t, handled, "acme/app s-0000aaaa11")
	if st := db.start("acme/app", "s-0000aaaa11"); st.MCPLogin != "octocat" || st.MCPID != 1 {
		t.Fatalf("after the renamed account's call-in: %+v, want octocat, account 1", st)
	}
	// The new owner of the old login doesn't even mark the start called
	// in (#2062): it isn't the account the launcher runs as.
	app.noteMCPCallIn(as("octo", 2), "acme/app", "octo/builder-s-0000bbbb22")
	waitCallIn(t, handled, "acme/app s-0000bbbb22")
	if st := db.start("acme/app", "s-0000bbbb22"); !st.CalledIn.IsZero() || st.MCPLogin != "" || st.MCPID != 0 {
		t.Fatalf("after the old login's new owner's call-in: %+v, want not called in", st)
	}
	// A start nobody called in for is the runs_as account's.
	report(context.Background(), "s-0000cccc33", usageFrom{login: "octocat", id: 1}, true)
	report(context.Background(), "s-0000cccc33", usageFrom{login: "octo", id: 2}, false)
	report(context.Background(), "s-0000cccc33", usageFrom{login: "octo"}, false) // maker not known: fail closed

	// A launcher saved before IDs were kept compares logins.
	report(context.Background(), "s-0000dddd44", usageFrom{login: "octo", id: 2}, true)
	report(context.Background(), "s-0000dddd44", usageFrom{login: "octocat", id: 1}, false)
}

// #1159: a start that kept only a login (alice) on a launcher that runs
// as another login now (bob, account 2): nobody may report for it, neither
// bob nor alice, over the connector, with a key or with its start key
// (fail closed). A start key reporting for a login-only start on a
// launcher that keeps the start's login and its account ID is compared by
// account: the renamed account reports, the old login's new holder
// doesn't.
func TestLoginOnlyStartOwner(t *testing.T) {
	t.Parallel()

	_, app := connectorApp(t, "write")
	db := &fakeLaunchers{saved: map[string]launcher.Launcher{}}
	app.Launch.Store = idLaunchers{db}
	app.Usage = &fakeUsage{ids: map[string]bool{}}
	now := time.Now()
	app.Now = func() time.Time { return now }
	db.saved["l-bob"] = launcher.Launcher{ID: "l-bob", Repo: "acme/app", RunsAs: "bob", RunsAsID: 2}
	db.saved["l-octo"] = launcher.Launcher{ID: "l-octo", Repo: "acme/app", RunsAs: "octo", RunsAsID: 1}
	db.starts = []launcher.Start{
		{ID: "s-0000aaaa11", Repo: "acme/app", LauncherID: "l-bob", At: now.Add(-time.Hour), CalledIn: now, MCPLogin: "alice"},
		{ID: "s-0000bbbb22", Repo: "acme/app", LauncherID: "l-octo", At: now.Add(-time.Hour), CalledIn: now, MCPLogin: "octo"},
	}
	as, report := usageReporter(t, app, now)

	// The launcher's runs_as changed after the start: nobody.
	report(as("bob", 2), "s-0000aaaa11", usageFrom{login: "bob", mcp: true}, false)
	report(context.Background(), "s-0000aaaa11", usageFrom{login: "bob", id: 2}, false)
	report(as("alice", 7), "s-0000aaaa11", usageFrom{login: "alice", mcp: true}, false)
	report(context.Background(), "s-0000aaaa11", usageFrom{login: "alice", id: 7}, false)
	report(context.Background(), "s-0000aaaa11", usageFrom{login: "alice"}, false)
	report(context.Background(), "s-0000aaaa11", usageFrom{start: "s-0000aaaa11", login: "bob", id: 2}, false)
	report(context.Background(), "s-0000aaaa11", usageFrom{start: "s-0000aaaa11", login: "alice", id: 7}, false)
	if st := db.start("acme/app", "s-0000aaaa11"); st.MCPLogin != "alice" || st.MCPID != 0 {
		t.Fatalf("start changed: %+v", st)
	}

	// Its start key, by account: octo (account 1) renamed to octocat
	// reports; account 2 holding "octo" now doesn't, nor does a key whose
	// maker's account isn't known.
	report(context.Background(), "s-0000bbbb22", usageFrom{start: "s-0000bbbb22", login: "octocat", id: 1}, true)
	report(context.Background(), "", usageFrom{start: "s-0000bbbb22", login: "octocat", id: 1}, true)
	report(context.Background(), "s-0000bbbb22", usageFrom{start: "s-0000bbbb22", login: "octo", id: 2}, false)
	report(context.Background(), "s-0000bbbb22", usageFrom{start: "s-0000bbbb22", login: "octo"}, false)
}

// #1173: a start that never called in, whose launcher was removed, has no
// owner Mergepace can tell any more: nobody may report for it, with a key,
// its start key or over the connector (fail closed), and the refusal says
// so. A start that called in keeps its owner.
func TestRemovedLauncherStartOwner(t *testing.T) {
	t.Parallel()

	_, app := connectorApp(t, "write")
	db := &fakeLaunchers{saved: map[string]launcher.Launcher{}}
	app.Launch.Store = idLaunchers{db}
	app.Usage = &fakeUsage{ids: map[string]bool{}}
	now := time.Now()
	app.Now = func() time.Time { return now }
	db.starts = []launcher.Start{
		sentStart("acme/app", "s-0000aaaa11", "l-gone", now.Add(-time.Hour)),
		{ID: "s-0000bbbb22", Repo: "acme/app", LauncherID: "l-gone", At: now.Add(-time.Hour), CalledIn: now, MCPLogin: "octo", MCPID: 1},
	}
	n := 0
	report := func(ctx context.Context, start string, from usageFrom, want int) string {
		t.Helper()
		n++
		rep := usage.Report{Repo: "acme/app", ReportID: fmt.Sprintf("r%d", n), StartID: start, Tokens: usage.Tokens{Read: new(int64(1))}}
		code, out := app.takeUsage(ctx, rep, from, now)
		if (want < 400 && code >= 400) || (want >= 400 && code != want) {
			t.Fatalf("%+v's report for %s: %d %s, want %d", from, start, code, out, want)
		}
		return out
	}
	as := context.WithValue(context.Background(), mcpUserKey{}, &oauth.User{Login: "octo", ID: 1})
	out := report(context.Background(), "s-0000aaaa11", usageFrom{login: "octo", id: 1}, http.StatusForbidden)
	if !strings.Contains(out, "launcher was removed") || !strings.Contains(out, "Starts made from now on report as usual") {
		t.Fatalf("refusal doesn't say why: %s", out)
	}
	report(context.Background(), "s-0000aaaa11", usageFrom{start: "s-0000aaaa11", login: "octo", id: 1}, http.StatusForbidden)
	report(as, "s-0000aaaa11", usageFrom{login: "octo", mcp: true}, http.StatusForbidden)
	if st := db.start("acme/app", "s-0000aaaa11"); !st.CalledIn.IsZero() {
		t.Fatalf("a refused report marked the start called in: %+v", st)
	}
	// Called in before the launcher went: its account reports.
	report(context.Background(), "s-0000bbbb22", usageFrom{login: "octo", id: 1}, http.StatusAccepted)
	report(context.Background(), "s-0000bbbb22", usageFrom{login: "other", id: 2}, http.StatusForbidden)
}

// #309: a report is counted in the usage budgets of its repository's
// chain: the levels that have one, the per-run limits by role, the
// server's weights. When the settings can't be read, nothing is saved.
func TestUsageBudgetCount(t *testing.T) {
	t.Parallel()

	_, app, _, fl, _ := levelsSite(t)
	two := 2.0
	app.Config.Usage.Weights = map[string]config.UsageWeights{"tool-x": {Read: &two}}
	fu := &fakeUsage{ids: map[string]bool{}}
	app.Usage = fu
	ctx := context.Background()
	now := app.Now()
	rep := usage.Report{Repo: "acme/app", ReportID: "b1", Kind: "final", Tokens: usage.Tokens{Read: ptr64(10)}}

	// No budget anywhere: no levels, no cap, but still counted (so the
	// run's reservations are filled and released).
	if code, out := app.takeUsage(ctx, rep, usageFrom{login: "octo"}, now); code != http.StatusAccepted {
		t.Fatalf("no budget: %d %s", code, out)
	}
	c := fu.meta[0].Count
	if c == nil || len(c.Levels) != 0 || c.TwiceReserved || c.RunLimits != nil {
		t.Fatalf("no budget: count %+v", c)
	}
	if w := c.Weights("tool-x"); w.Read != 2 || w.Written != usage.DefaultWeights().Written {
		t.Errorf("weights for a source: %+v", w)
	}

	budget := settings.Budgets{{Amount: 1_000_000, Window: settings.WindowRolling, Hours: 5}}
	fl.set(&fl.org, levelsOrg, levels.UsageBudgets, levels.Entry{Value: budget})
	fl.set(&fl.repo, levelsRepo, levels.UsageBudgets, levels.Entry{Value: append(budget, settings.Budget{Amount: 5_000_000, Window: settings.WindowRolling, Hours: 168})})
	fl.set(&fl.repo, levelsRepo, levels.RunUsage, levels.Entry{Value: settings.RunUsage{"builder": 400_000}})
	app.LevelsChanged()
	got, err := app.budgetCount(ctx, "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	want := []store.BudgetLevel{{Kind: store.BudgetOrg, Key: levelsOrg.ID}, {Kind: store.BudgetRepo, Key: levelsRepo.ID}, {Kind: store.BudgetRepo, Key: levelsRepo.ID}}
	if !slices.Equal(got.Levels, want) {
		t.Errorf("levels = %+v, want %+v", got.Levels, want)
	}
	if !got.TwiceReserved || len(got.RunLimits) != 1 || got.RunLimits["builder"] != 400_000 {
		t.Errorf("per-run limits: twice %v, %v", got.TwiceReserved, got.RunLimits)
	}
	rep.ReportID = "b2"
	if code, _ := app.takeUsage(ctx, rep, usageFrom{login: "octo"}, now); code != http.StatusAccepted || len(fu.meta) != 2 || len(fu.meta[1].Count.Levels) != 3 {
		t.Fatalf("with budgets: %d, %+v", code, fu.meta)
	}

	// Settings that can't be read: refused, nothing saved, try again.
	_, app2, _, fl2, _ := levelsSite(t)
	fl2.setFail(true)
	fu2 := &fakeUsage{ids: map[string]bool{}}
	app2.Usage = fu2
	code, out := app2.takeUsage(ctx, rep, usageFrom{login: "octo"}, app2.Now())
	if code != http.StatusServiceUnavailable || !strings.Contains(out, "usage budgets just now") || len(fu2.got) != 0 {
		t.Fatalf("settings can't be read: %d %q, saved %d", code, out, len(fu2.got))
	}
	if _, err := app2.budgetCount(ctx, "acme/app"); err == nil {
		t.Error("budgetCount with settings that can't be read gave no error")
	}
}

// #313: the dispatcher reads the repository's usage settings in force,
// fresh each run: budgets down the chain, quiet hours, and the plan limit
// with the level that holds all. While settings at levels are off there are
// none, and unreadable ones are an error (the dispatcher starts nothing).
func TestDispatchUsageChain(t *testing.T) {
	t.Parallel()

	_, app, _, fl, later := levelsSite(t)
	ctx := context.Background()
	budget := func(n int64) settings.Budgets {
		return settings.Budgets{{Amount: n, Window: settings.WindowRolling, Hours: 5}}
	}
	fl.set(&fl.org, levelsOrg, levels.UsageBudgets, levels.Entry{Value: budget(900_000)})
	fl.set(&fl.org, levelsOrg, levels.PlanLimit, levels.Entry{Value: settings.PlanLimit{Percent: 80, HoldsAll: true}})
	fl.set(&fl.repo, levelsRepo, levels.UsageBudgets, levels.Entry{Value: budget(300_000)})
	fl.set(&fl.repo, levelsRepo, levels.QuietHours, levels.Entry{Value: settings.QuietHours{"mon": {1, 2}}})

	c, err := app.DispatchUsageChain(ctx, "acme/app")
	if err != nil || c.Off {
		t.Fatalf("chain %+v, %v", c, err)
	}
	if len(c.Budgets) != 2 {
		t.Fatalf("%d budgets, want the organization's and the repository's: %+v", len(c.Budgets), c.Budgets)
	}
	kinds := map[string]int64{}
	for _, b := range c.Budgets {
		kinds[b.Level.Kind] = b.Budget.Budget.Amount
		if own := b.Level.Kind == store.BudgetRepo; b.Budget.Own != own {
			t.Errorf("%s budget Own = %v", b.Level.Kind, b.Budget.Own)
		}
	}
	if kinds[store.BudgetOrg] != 900_000 || kinds[store.BudgetRepo] != 300_000 {
		t.Errorf("budgets by level: %v", kinds)
	}
	if !c.QuietHours.Quiet("mon", 1) || c.PlanPercent != 80 ||
		len(c.PlanLevels) != 1 || c.PlanLevels[0] != (store.BudgetLevel{Kind: store.BudgetOrg, Key: levelsOrg.ID}) {
		t.Errorf("quiet hours %v, plan percent %d, plan levels %v", c.QuietHours, c.PlanPercent, c.PlanLevels)
	}

	// The budgets count a report the same way (the stats worker's end of
	// runs uses them).
	n, err := app.BudgetCountFor(ctx, "acme/app")
	if err != nil || len(n.Levels) != 2 {
		t.Fatalf("budget count %+v, %v", n, err)
	}

	// A change is read once the settings version is checked again.
	later(15 * time.Second)
	fl.set(&fl.repo, levelsRepo, levels.UsageBudgets, levels.Entry{Value: budget(100_000)})
	if c, err = app.DispatchUsageChain(ctx, "acme/app"); err != nil || c.Budgets[1].Budget.Budget.Amount != 100_000 {
		t.Fatalf("after a change: %+v, %v", c.Budgets, err)
	}

	// Unreadable settings are an error, never "no limit".
	fl.setFail(true)
	app.levels.cache.Reset()
	if _, err := app.DispatchUsageChain(ctx, "acme/app"); err == nil {
		t.Fatal("unreadable settings answered with a chain")
	}
}

func TestDispatchUsageChainOffWithoutLevels(t *testing.T) {
	t.Parallel()

	_, app, _, _, _ := levelsSite(t)
	app.UseLevels(func(context.Context) bool { return false }, func() LevelsStore { return &fakeLevels{} })
	c, err := app.DispatchUsageChain(context.Background(), "acme/app")
	if err != nil || !c.Off {
		t.Fatalf("with the switch off: %+v, %v; want Off", c, err)
	}
}

// usageReporter gives a test the connector context for a login and a
// step that takes one usage report as that account and fails the test
// unless the answer is what want says.
func usageReporter(t *testing.T, app *Server, now time.Time) (func(string, int64) context.Context, func(context.Context, string, usageFrom, bool)) {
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
			t.Fatalf("%s's report for %s (%+v): %d %s, want it taken", from.login, start, from, code, out)
		}
		if !want && code != http.StatusForbidden {
			t.Fatalf("%s's report for %s (%+v): %d %s, want it refused", from.login, start, from, code, out)
		}
	}
	return as, report
}
