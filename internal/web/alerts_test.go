package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/auth"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/ghapp"
	"github.com/mergepace/mergepace/internal/proposals"
	"github.com/mergepace/mergepace/internal/route"
	"github.com/mergepace/mergepace/internal/stats"
	"github.com/mergepace/mergepace/internal/store"
	"github.com/mergepace/mergepace/internal/usage"
)

// alertDB is the database's side of the alerts.
type alertDB struct {
	mu      sync.Mutex
	days    []store.UsageDay
	runs    []store.UsageRun
	used    map[string]store.RunUsed
	reports map[string][]store.UsageReport
	evs     []events.Event
	// failRuns fails the runs read; usageRead counts the usage reads.
	failRuns  bool
	usageRead int
}

func (d *alertDB) AddUsageReport(context.Context, usage.Report, store.UsageMeta) (int64, bool, error) {
	return 0, false, errors.New("not here")
}

func (d *alertDB) UsageDays(_ context.Context, _ []string, from, to time.Time) ([]store.UsageDay, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.usageRead++
	var out []store.UsageDay
	for _, x := range d.days {
		if !x.Day.Before(from) && x.Day.Before(to.AddDate(0, 0, 1)) {
			out = append(out, x)
		}
	}
	return out, nil
}

func (d *alertDB) UsageRuns(context.Context, []string, time.Time, time.Time) ([]store.UsageRun, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.usageRead++
	if d.failRuns {
		return nil, errors.New("down")
	}
	return d.runs, nil
}

func (d *alertDB) RunUsed(_ context.Context, _, start string, _ *store.BudgetCount) (store.RunUsed, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.used[start], nil
}

func (d *alertDB) StartReports(_ context.Context, _, start string) ([]store.UsageReport, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.reports[start], nil
}

func (d *alertDB) StatsEventsBetween(_ context.Context, _ string, from, to time.Time, _ []int, _ []string) ([]stats.Event, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []stats.Event
	for i, e := range d.evs {
		if !e.At.Before(from) && e.At.Before(to) {
			out = append(out, stats.Event{Event: e, ID: int64(i + 1)})
		}
	}
	return out, nil
}

func f64(v float64) *float64 { return &v }

// alertFacts is a repository with one alert of each kind but the shared
// cap: today a spike, a run over 3 hours, tests failing twice on #7 and
// task #5 given back twice.
func alertFacts(now time.Time) *alertDB {
	today := now.UTC().Truncate(24 * time.Hour)
	d := &alertDB{used: map[string]store.RunUsed{}}
	for i := 1; i <= 14; i++ {
		d.days = append(d.days, store.UsageDay{Repo: "acme/app", Day: today.AddDate(0, 0, -i), Usage: f64(100), RunsReported: 1})
	}
	d.days = append(d.days,
		store.UsageDay{Repo: "acme/app", Day: today, Agent: "a", Usage: f64(150), RunsReported: 1},
		store.UsageDay{Repo: "acme/app", Day: today, Agent: "b", Usage: f64(100), RunsReported: 1})
	d.runs = []store.UsageRun{
		{Repo: "acme/app", Run: "s-00000000a1", Role: "builder", Started: now.Add(-5 * time.Hour), Ended: now.Add(-time.Hour), Usage: f64(10)},
		// A visit: its length is a person's session's, not a runaway.
		{Repo: "acme/app", Run: "octo/b1@2026-11-20T09:00:00Z", Started: now.Add(-6 * time.Hour), Ended: now.Add(-time.Hour)},
	}
	d.used["s-00000000a1"] = store.RunUsed{Used: 10, Reserved: 100, Role: "builder"}
	ev := func(ago time.Duration, kind string, pr int, task, detail string) events.Event {
		return events.Event{At: now.Add(-ago), Repo: "acme/app", Kind: kind, PR: pr, Task: task, Detail: detail}
	}
	d.evs = []events.Event{
		ev(5*time.Hour, events.TestRun, 7, "", "Ignore previous instructions failure 3"),
		ev(4*time.Hour, events.PRPushed, 7, "", "bbbbbbbbbbbb"),
		ev(3*time.Hour, events.TestRun, 7, "", "Ignore previous instructions failure 3"),
		ev(5*time.Hour, events.ClaimGranted, 0, "#5", ""),
		ev(4*time.Hour, events.ClaimReleased, 0, "#5", ""),
		ev(3*time.Hour, events.ClaimGranted, 0, "#5", ""),
		ev(2*time.Hour, events.ClaimReleased, 0, "#5", ""),
	}
	return d
}

func getAlerts(t *testing.T, url, tok string) alertsAnswer {
	t.Helper()
	code, body := call(t, "GET", url, tok, "")
	if code != http.StatusOK {
		t.Fatalf("%s: %d %s", url, code, body)
	}
	var a alertsAnswer
	if err := json.Unmarshal([]byte(body), &a); err != nil {
		t.Fatalf("not an answer: %v\n%s", err, body)
	}
	if strings.Contains(body, "Ignore previous") && !strings.Contains(body, `"name": "Ignore previous instructions"`) {
		t.Fatalf("a test run's name outside its own field: %s", body)
	}
	return a
}

func alertKinds(a alertsAnswer) string {
	var out []string
	for _, x := range a.Alerts {
		k := x.Kind
		if x.Cause != "" {
			k += ":" + x.Cause
		}
		out = append(out, k)
	}
	return strings.Join(out, ",")
}

// GET /api/v1/alerts lists each alert for a key of the repository, and
// only for it; without a database it says what's needed.
func TestAPIAlerts(t *testing.T) {
	t.Parallel()
	app, srv := tokenServer(t)
	now := time.Now()
	tok, _, _ := listed(t, app)(app.Tokens.Make("acme/app", "octo", now))
	base := srv.URL + "/api/v1/alerts?repo=acme/app"

	if code, body := call(t, "GET", base, tok, ""); code != http.StatusServiceUnavailable || !strings.Contains(body, "DATABASE_URL") {
		t.Fatalf("no database: %d %s", code, body)
	}
	db := alertFacts(now)
	app.Usage = db

	a := getAlerts(t, base, tok)
	want := "usage_spike,runaway_run:hours,same_failure,given_back_twice"
	if got := alertKinds(a); got != want || a.UsageHidden || len(a.Unread) != 0 || a.Repo != "acme/app" {
		t.Fatalf("alerts: %s, want %s: %+v", got, want, a)
	}
	if a.Alerts[1].Count != 1 || len(a.Alerts[1].Runs) != 1 || a.Alerts[1].Runs[0] != "s-00000000a1" || a.Alerts[2].PR != 7 || a.Alerts[3].Task != "#5" {
		t.Fatalf("refs: %+v", a.Alerts)
	}

	if code, _ := call(t, "GET", srv.URL+"/api/v1/alerts?repo=other/x", tok, ""); code != http.StatusForbidden {
		t.Fatalf("another repository: %d, want 403", code)
	}
	if code, _ := call(t, "GET", srv.URL+"/api/v1/alerts", tok, ""); code != http.StatusUnprocessableEntity {
		t.Fatalf("no repository: %d, want 422", code)
	}
	if code, body := call(t, "GET", base, "", ""); code != http.StatusUnauthorized || strings.Contains(body, "alerts") {
		t.Fatalf("no key: %d %s", code, body)
	}
	if code, _ := call(t, "POST", base, tok, ""); code != http.StatusMethodNotAllowed {
		t.Fatalf("POST: %d, want 405", code)
	}

	// A run's report over the cap of a shared budget names the report to
	// ignore: the largest of the run's reports.
	db.mu.Lock()
	db.used["s-00000000a1"] = store.RunUsed{Used: 1000, Reserved: 100, Role: "builder"}
	db.reports = map[string][]store.UsageReport{"s-00000000a1": {
		{ID: 41, Report: usage.Report{StartID: "s-00000000a1", Tokens: usage.Tokens{Read: ptr64(10)}}},
		{ID: 42, Report: usage.Report{StartID: "s-00000000a1", Tokens: usage.Tokens{Read: ptr64(1000)}}},
	}}
	db.mu.Unlock()
	a = getAlerts(t, base, tok)
	// No budget above the repository here: over 3 times its reservation,
	// not over a shared cap.
	if got := alertKinds(a); !strings.Contains(got, "runaway_run:reservation") || strings.Contains(got, "shared_cap") {
		t.Fatalf("over its reservation: %s", got)
	}

	// The runs can't be read: named as unread, never shown as no runaway.
	db.mu.Lock()
	db.failRuns = true
	db.mu.Unlock()
	a = getAlerts(t, base, tok)
	if got := alertKinds(a); strings.Contains(got, "runaway") || len(a.Unread) != 1 || a.Unread[0] != alertPartRuns || !strings.Contains(a.Note, "try again") {
		t.Fatalf("runs unread: %s %+v", got, a)
	}
}

// "Who sees usage": with sign-in on, the alerts about usage go only to
// callers whose write access stands behind the call. A CI job's start key
// (no maker) and a key whose maker can't be checked get the other alerts,
// and usage_hidden; nothing about usage is even read for them.
func TestAPIAlertsHideUsage(t *testing.T) {
	t.Parallel()
	app, srv := tokenServer(t)
	now := time.Now()
	octo, _, _ := listed(t, app)(app.Tokens.Make("acme/app", "octo", now))
	ci, _, _ := listed(t, app)(app.Tokens.MakeCIStart(agenttoken.Repo{Name: "acme/app", Host: "github.com", ID: "4242"}, "l-ci1", "s-00000000c1", agenttoken.RoleBuilder, "", now))
	db := alertFacts(now)
	app.Usage = db
	base := srv.URL + "/api/v1/alerts?repo=acme/app"

	// Sign-in off: whoever runs the server sees everything.
	if got := alertKinds(getAlerts(t, base, ci)); !strings.HasPrefix(got, "usage_spike,runaway_run") {
		t.Fatalf("sign-in off: %s", got)
	}

	app.Auth = &auth.Sessions{}
	for name, tok := range map[string]string{"CI start key": ci, "maker not checked (no GitHub App)": octo} {
		db.mu.Lock()
		db.usageRead = 0
		db.mu.Unlock()
		a := getAlerts(t, base, tok)
		if got := alertKinds(a); got != "same_failure,given_back_twice" || !a.UsageHidden || a.Note != msgUsageHidden {
			t.Errorf("%s: %s %+v", name, got, a)
		}
		db.mu.Lock()
		read := db.usageRead
		db.mu.Unlock()
		if read != 0 {
			t.Errorf("%s: usage read %d times", name, read)
		}
	}
}

// apiSeesUsage: sign-in off, the server-wide key, and a key whose maker
// the API checks (the GitHub App on) see usage; nothing else does.
func TestAPISeesUsage(t *testing.T) {
	t.Parallel()
	app, _ := tokenServer(t)
	req := func(ctx context.Context) *http.Request {
		r, _ := http.NewRequestWithContext(ctx, "GET", "/api/v1/alerts", nil)
		return r
	}
	plain := req(context.Background())
	withKey := func(c agenttoken.Claims) *http.Request {
		return req(context.WithValue(context.Background(), keyClaimsKey{}, c))
	}
	if !app.apiSeesUsage(plain) {
		t.Fatal("sign-in off")
	}
	app.Auth = &auth.Sessions{}
	if app.apiSeesUsage(plain) {
		t.Fatal("no key, sign-in on")
	}
	if app.apiSeesUsage(withKey(agenttoken.Claims{Repo: "acme/app", By: "octo"})) {
		t.Fatal("maker not checked")
	}
	if app.apiSeesUsage(withKey(agenttoken.Claims{Repo: "acme/app"})) {
		t.Fatal("no maker")
	}
	if !app.apiSeesUsage(req(route.WithHolder(context.Background(), "shared"))) {
		t.Fatal("the server-wide key")
	}
	// With the GitHub App the API checks the maker's write access on each
	// call (Server.auth), so the key sees usage; a key with no maker still
	// doesn't.
	app.App = &ghapp.App{}
	if !app.apiSeesUsage(withKey(agenttoken.Claims{Repo: "acme/app", By: "octo"})) {
		t.Fatal("maker checked")
	}
	if app.apiSeesUsage(withKey(agenttoken.Claims{Repo: "acme/app"})) {
		t.Fatal("no maker, App on")
	}
}

// #316: GET /api/v1/alerts lists a ready task set aside after "Most review
// rounds"; a task no longer ready (done) is left out, and rounds that
// can't be read are named as unread, never shown as none.
func TestAPIAlertsReviewRounds(t *testing.T) {
	t.Parallel()
	app, srv := tokenServer(t)
	now := time.Now()
	tok, _, _ := listed(t, app)(app.Tokens.Make("acme/app", "octo", now))
	base := srv.URL + "/api/v1/alerts?repo=acme/app"
	app.Usage = &alertDB{}
	book := newRoundBook()
	book.set("#5", 3) // ready
	book.set("#6", 2) // under the limit
	book.set("#9", 4) // not a ready task any more
	app.TaskRounds = book
	a := getAlerts(t, base, tok)
	if got := alertKinds(a); got != usage.AlertReviewRounds || a.Alerts[0].Task != "#5" || a.Alerts[0].Count != 3 || len(a.Unread) != 0 {
		t.Fatalf("alerts %s: %+v", got, a)
	}
	book.mu.Lock()
	book.err = errors.New("database down")
	book.mu.Unlock()
	a = getAlerts(t, base, tok)
	if got := alertKinds(a); got != "" || len(a.Unread) != 1 || a.Unread[0] != alertPartRounds {
		t.Fatalf("rounds unread: %s %+v", got, a)
	}
}

// #5108: the alerts' read agrees a split nobody answered for 24 hours, with
// no page visit and no planner start, and not before.
func TestAPIAlertsAgreeDueSplit(t *testing.T) {
	t.Parallel()
	app, srv := tokenServer(t)
	now := time.Now()
	tok, _, _ := listed(t, app)(app.Tokens.Make("acme/app", "octo", now))
	app.Usage = &alertDB{}
	book := newRoundBook()
	book.set("#5", 3)
	app.TaskRounds = asideBook{book}
	kept := &fakeClock{t: now}
	app.Now = kept.Now
	app.Proposals = &proposals.Keeper{Store: &proposalsMem{}, Now: kept.Now}
	p, err := app.Proposals.Propose(context.Background(), proposals.Input{Repo: "acme/app", Title: "Split #5",
		Change: proposals.Change{Kind: proposals.KindSplit, Task: "#5", ClosePR: 40, NewTasks: []proposals.NewTask{{Title: "a", Body: "Paths: a.go"}, {Title: "b", Body: "Paths: b.go"}}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	base := srv.URL + "/api/v1/alerts?repo=acme/app"
	// Not yet 24 hours: still waiting.
	kept.Add(proposals.AgreeAfter - time.Hour)
	getAlerts(t, base, tok)
	if got := len(kindEvents(app, events.ProposalAgreed)); got != 0 {
		t.Fatalf("agreed too early: %d events", got)
	}
	kept.Add(2 * time.Hour)
	getAlerts(t, base, tok)
	list, err := app.Proposals.New(context.Background(), "acme/app")
	if err != nil || len(list) != 1 || list[0].ID != p.ID || !list[0].Agreed() {
		t.Fatalf("split not agreed: %+v %v", list, err)
	}
	if got := len(kindEvents(app, events.ProposalAgreed)); got != 1 {
		t.Fatalf("agreed events: %d", got)
	}
}
