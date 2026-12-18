package web

import (
	"context"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/orglimits"
	"github.com/mergepace/mergepace/internal/replay"
	"github.com/mergepace/mergepace/internal/settings"
)

// While a repository's settings can't be read, its pace target is
// unknown: All repositories still counts the agents, never "of up to 0"
// (one number, #1879).
func TestOrgAgentsOfUnknown(t *testing.T) {
	t.Parallel()

	s, _ := orgSite(t)
	ctx := context.Background()
	if _, err := s.Router.Status(ctx, "acme/app"); err != nil { // the router holds acme/app
		t.Fatal(err)
	}
	s.Router.ConfigFor = func(string) (config.Config, error) {
		return config.Config{}, settings.ErrRepoIDUnknown
	}
	if st, _ := s.Router.Status(ctx, "acme/app"); !st.TargetUnknown {
		t.Fatalf("status %+v: want the target unknown", st)
	}
	o := s.orgPage(ctx, []string{"acme/app"})
	var row orgRow
	for _, g := range o.Groups {
		for _, r := range g.Rows {
			if r.Name == "acme/app" {
				row = r
			}
		}
	}
	if row.Agents != "0" {
		t.Fatalf("agents %q, want \"0\" (%+v)", row.Agents, row)
	}
	if body := renderOrg(t, s, o); strings.Contains(body, "of up to") {
		t.Fatalf("page:\n%s", body)
	}
}

// #1259: All repositories reads every repository's Setup rows with one
// Prefetch per page view, of all the page's repositories, so each Latest
// after it reads nothing more (#1296: a row's Latest is asked once per
// view, and never for a repository the Prefetch left out).
func TestOrgPrefetchesSetupOncePerPage(t *testing.T) {
	t.Parallel()

	s, _ := orgSite(t)
	cs := &countingSetup{fakeSetup: fakeSetup{ok: true, checked: setupChecked}}
	s.Setup = cs
	repos := []string{"acme/app", "acme/other", "beta/tool"}
	// A row reads its Setup count only from a snapshot the router already
	// holds: hold one for acme/app (the fake code host's only repository);
	// the other rows show what is kept and ask Latest nothing.
	if _, err := s.Router.OpenPulls(context.Background(), "acme/app"); err != nil {
		t.Fatal(err)
	}
	for view := 1; view <= 2; view++ {
		s.orgPage(context.Background(), repos)
		cs.mu.Lock()
		got := len(cs.prefetch)
		last := cs.prefetch[len(cs.prefetch)-1]
		latest := maps.Clone(cs.latest)
		beyond := cs.beyond
		cs.mu.Unlock()
		if got != view {
			t.Fatalf("after %d page views: %d Prefetch calls, want %d", view, got, view)
		}
		if strings.Join(last, ",") != strings.Join(repos, ",") {
			t.Errorf("Prefetch got %q, want every repository on the page %q", last, repos)
		}
		if latest["acme/app"] != view || len(latest) != 1 || beyond != 0 {
			t.Errorf("after %d page views: Latest calls %v, %d beyond the prefetch; want acme/app's %d, none beyond", view, latest, beyond, view)
		}
	}
}

// #1542: at 80% of a cap, All repositories shows one line: at the top
// with one organization, under its heading with several; 400 of 500
// shows, 399 doesn't; a lowered cap says no more can be added. Only the
// person's organizations are counted, and a store that can't count
// leaves the lines out.
func TestOrgLimitLines(t *testing.T) {
	t.Parallel()

	s, _ := orgSite(t)
	f := withOrgUse(s, map[string]orglimits.Counts{
		"fabrikam": {orglimits.Repositories: 400},
		"calm":     {orglimits.Repositories: 399},
		"other":    {orglimits.Repositories: 499},
		"lower":    {orglimits.Launchers: 7},
	})
	l := orglimits.From(config.OrgLimits{Orgs: map[string]config.OrgCaps{"lower": {Launchers: new(5)}}})
	s.limits().caps = &l

	o := s.orgPage(context.Background(), []string{"fabrikam/app", "fabrikam/web"})
	if want := []string{"fabrikam uses 400 of 500 repositories this server allows."}; !slices.Equal(o.Limits, want) {
		t.Errorf("one organization: %q, want %q", o.Limits, want)
	}
	html := renderOrg(t, s, o)
	if !strings.Contains(html, `<div class="ui-notice warn" role="status"><p>fabrikam uses 400 of 500 repositories this server allows.</p>`) {
		t.Errorf("the line isn't on the page:\n%s", html)
	}
	if got := f.asked[len(f.asked)-1]; !slices.Equal(got, []string{"fabrikam"}) {
		t.Errorf("counted %q, want only fabrikam", got)
	}

	o = s.orgPage(context.Background(), []string{"calm/x", "lower/y", "fabrikam/app"})
	if len(o.Limits) != 0 {
		t.Errorf("with several organizations nothing at the top: %q", o.Limits)
	}
	got := map[string][]string{}
	for _, g := range o.Groups {
		got[g.Name] = g.Limits
	}
	if len(got["calm"]) != 0 {
		t.Errorf("399 of 500 shows a line: %q", got["calm"])
	}
	if want := []string{"lower has 7 launchers; this server allows 5, so no more can be added."}; !slices.Equal(got["lower"], want) {
		t.Errorf("lowered cap: %q, want %q", got["lower"], want)
	}
	for _, g := range o.Groups {
		if len(g.Limits) > 0 && !g.Open {
			t.Errorf("%s's group has a limit line but is closed: the warning would be hidden", g.Name)
		}
		for _, line := range g.Limits {
			if !strings.HasPrefix(line, g.Name+" ") {
				t.Errorf("%s's group names another organization: %q", g.Name, line)
			}
		}
	}
	html = renderOrg(t, s, o)
	if !regexp.MustCompile(`<details class="org-group card" aria-label="lower" open>`).MatchString(html) {
		t.Errorf("lower's group, with a limit line, isn't open:\n%s", html)
	}
	if strings.Contains(html, "other") {
		t.Error("the page names an organization the person doesn't have")
	}

	f.down = true
	if o := s.orgPage(context.Background(), []string{"fabrikam/app"}); len(o.Limits) != 0 {
		t.Errorf("counts unreadable: %q, want no line", o.Limits)
	}
}

// #1980: while the server is young, All repositories starts the missing
// 7-day reports itself, one per visit and at most one each orgReportGap
// (no burst on page load), fetches its numbers again while one is read,
// leaves one replay slot free for people (#2047), and leaves a failed one
// alone for orgReportRetry.
func TestOrgStartsMissingReports(t *testing.T) {
	t.Parallel()

	s, _ := orgSite(t)
	var started []*job
	s.runReport = func(j *job) { started = append(started, j) } // under s.mu: no lock here
	now := s.started
	s.Now = func() time.Time { return now }
	ctx := context.Background()
	repos := []string{"acme/app", "acme/other", "acme/third"}
	o := s.orgPage(ctx, repos)
	if len(started) != 1 || started[0].Days != 7 || o.Refresh != orgRefreshAfter || o.MergedLoading != 3 {
		t.Fatalf("first visit started %d reports, refresh %d, merged loading %d; want 1, %d, 3", len(started), o.Refresh, o.MergedLoading, orgRefreshAfter)
	}
	// A second visit at once starts none, and still fetches again.
	if o = s.orgPage(ctx, repos); len(started) != 1 || o.Refresh != orgRefreshAfter {
		t.Fatalf("visit within the gap started %d reports, refresh %d", len(started), o.Refresh)
	}
	// After the gap, with the first still read, none: the other replay
	// slot (of 2) is left for people, and a person's replay gets it.
	now = now.Add(orgReportGap)
	if s.orgPage(ctx, repos); len(started) != 1 {
		t.Fatalf("with one report read, started %d reports, want 1", len(started))
	}
	mine := &job{ID: "mine", Repo: "acme/app", Days: 30, Started: now}
	if !s.addJob(mine) {
		t.Fatal("a person's replay was refused while one 7-day report is read")
	}
	s.mu.Lock()
	mine.Done = true
	started[0].Done, started[0].Report = true, &replay.Report{PullsMerged: 4}
	s.mu.Unlock()
	// The first finishes with a report: the next missing one is started.
	s.orgPage(ctx, repos)
	if len(started) != 2 || strings.EqualFold(started[1].Repo, started[0].Repo) {
		t.Fatalf("after the first finished started %d reports: %v", len(started), started)
	}
	// The second fails: the third is started next, and the failed one
	// isn't tried again soon.
	s.mu.Lock()
	started[1].Done, started[1].Err = true, "read failed"
	s.mu.Unlock()
	now = now.Add(orgReportGap)
	o = s.orgPage(ctx, repos)
	if len(started) != 3 || strings.EqualFold(started[2].Repo, started[1].Repo) || o.MergedLoading != 2 {
		t.Fatalf("started %d reports (%v), merged loading %d", len(started), started, o.MergedLoading)
	}
	s.mu.Lock()
	started[2].Done, started[2].Err = true, "read failed"
	s.mu.Unlock()
	now = now.Add(orgReportGap)
	if s.orgPage(ctx, repos); len(started) != 3 {
		t.Errorf("with only failed reads left started %d reports, want 3", len(started))
	}
	// Past the loading window, nothing is started.
	now = s.started.Add(orgLoadingFor)
	if s.orgPage(ctx, repos); len(started) != 3 {
		t.Errorf("past the loading window started %d reports", len(started))
	}
}

// With a replay cap of 1, All repositories starts no report: the one
// slot is people's (#2047).
func TestOrgReportsLeaveASlot(t *testing.T) {
	t.Parallel()

	s, _ := orgSite(t)
	s.MaxRunning = 1
	n := 0
	s.runReport = func(*job) { n++ }
	if s.startOrgReport([]string{"acme/app"}) || n != 0 {
		t.Fatalf("with a cap of 1 started %d reports", n)
	}
	if !s.addJob(&job{ID: "mine", Repo: "acme/app", Days: 7, Started: s.Now()}) {
		t.Fatal("a person's replay was refused")
	}
}

// A failed read is tried again orgReportRetry after it failed, not after
// it started (#2047).
func TestOrgReportRetryFromFailure(t *testing.T) {
	t.Parallel()

	s, _ := orgSite(t)
	var started []*job
	s.runReport = func(j *job) { started = append(started, j) } // under s.mu: no lock here
	now := s.started
	s.Now = func() time.Time { return now }
	missing := []string{"acme/app"}
	if !s.startOrgReport(missing) || len(started) != 1 {
		t.Fatalf("started %d reports, want 1", len(started))
	}
	// The read takes 4 minutes, then fails (as run ends it: job.Ended).
	now = now.Add(4 * time.Minute)
	s.mu.Lock()
	started[0].Done, started[0].Err, started[0].Ended = true, "read failed", now
	s.mu.Unlock()
	failed := now
	// orgReportRetry after it started, but not after it failed: held.
	now = started[0].Started.Add(orgReportRetry)
	if s.startOrgReport(missing); len(started) != 1 {
		t.Fatalf("%v after the start, %v after the failure, started %d reports, want 1", orgReportRetry, now.Sub(failed), len(started))
	}
	now = failed.Add(orgReportRetry)
	if s.startOrgReport(missing); len(started) != 2 {
		t.Fatalf("%v after the failure started %d reports, want 2", orgReportRetry, len(started))
	}
}

// Issue #2922: a run fixing a pull request holds no claim, so it counts
// only through the starts. All repositories and the Overview count it
// the same, and when the starts can't be read just now the row keeps the
// number it had, never a smaller one that looks real.
func TestOrgAgentsWorkingCountsFixer(t *testing.T) {
	t.Parallel()

	s, _ := orgSite(t)
	db := &fakeLaunchers{saved: map[string]launcher.Launcher{}}
	s.Launch.Store = db
	now := time.Now()
	ctx := context.Background()
	if _, err := s.Router.Status(ctx, "acme/app"); err != nil { // the router holds acme/app
		t.Fatal(err)
	}
	if _, err := s.Router.Leases.Grant("acme/app", "builder-1", "#9", []string{"a.go"}, time.Hour, now); err != nil {
		t.Fatal(err)
	}
	db.starts = []launcher.Start{{ID: "s-cccccccccc", Repo: "acme/app", LauncherID: "l-1", Role: launcher.RoleBuilder, Rule: "changes", PR: 12,
		At: now.Add(-time.Minute), Result: launcher.ResultSent, CalledIn: now.Add(-30 * time.Second)}}
	agents := func() string {
		for _, g := range s.orgPage(ctx, []string{"acme/app"}).Groups {
			for _, r := range g.Rows {
				if r.Name == "acme/app" {
					return r.Agents
				}
			}
		}
		return ""
	}
	st, err := s.Router.Status(ctx, "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if st = s.withRunning(ctx, "acme/app", st); st.Agents != 2 {
		t.Fatalf("overview counts %d (%+v), want 2: a claim and a fixer", st.Agents, st.Running)
	}
	if got := agents(); got != "2" {
		t.Fatalf("All repositories counts %q, the Overview 2", got)
	}
	s.Launch.Store = failingStarts{db}
	s.Launch.running = runningCache{}
	if got := agents(); got != "2" {
		t.Fatalf("starts unreadable: All repositories shows %q, want the 2 it had", got)
	}
}
