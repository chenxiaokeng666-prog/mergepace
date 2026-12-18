package github

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
	"github.com/mergepace/mergepace/internal/config"
)

func TestCommitChecksStates(t *testing.T) {
	for _, tc := range []struct {
		name        string
		conclusions []string
		state       string
		want        string
	}{
		{"nothing yet", nil, "", ChecksNone},
		{"success", []string{"success"}, "", ChecksPassing},
		{"neutral", []string{"neutral"}, "", ChecksPassing},
		{"skipped", []string{"skipped"}, "", ChecksPassing},
		{"status success", nil, "success", ChecksPassing},
		{"in progress", []string{""}, "", ChecksPending},
		{"status pending", []string{"success"}, "pending", ChecksPending},
		{"failure", []string{"failure"}, "", ChecksFailing},
		{"timed out", []string{"timed_out"}, "", ChecksFailing},
		{"startup failure", []string{"startup_failure"}, "", ChecksFailing},
		{"unknown conclusion", []string{"something_new"}, "", ChecksFailing},
		{"status failure", []string{"success"}, "failure", ChecksFailing},
		{"status error", []string{"success"}, "error", ChecksFailing},
		{"cancelled", []string{"success", "cancelled"}, "", ChecksStopped},
		{"stale", []string{"stale"}, "", ChecksStopped},
		{"action required", []string{"action_required"}, "success", ChecksStopped},
		{"failing wins over stopped", []string{"cancelled", "failure"}, "", ChecksFailing},
		{"failing status wins over stopped", []string{"stale"}, "failure", ChecksFailing},
		{"pending wins over stopped", []string{"cancelled", ""}, "", ChecksPending},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := checksHost(t, tc.conclusions, tc.state)
			got, err := c.CommitChecks(context.Background(), "o", "r", "abc", "", 0)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// CommitCI says since when the oldest check run that no runner has taken
// was created; runs that started, or that wait for a person, don't count.
func TestCommitCIQueuedSince(t *testing.T) {
	var runs atomic.Pointer[string]
	set := func(s string) { runs.Store(&s) }
	set(`{"total_count":5,"check_runs":[
		{"name":"lint","status":"in_progress","started_at":"2026-11-06T07:00:00Z","app":{"id":2}},
		{"name":"test","status":"queued","started_at":"2026-11-06T07:20:00Z","app":{"id":2}},
		{"name":"build","status":"queued","started_at":"2026-11-06T07:15:00Z","app":{"id":2}},
		{"name":"deploy","status":"waiting","started_at":"2026-11-06T06:00:00Z","app":{"id":2}},
		{"name":"ci-0","status":"queued","started_at":"2026-11-06T05:00:00Z","app":{"id":1}}]}`)
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/check-runs"):
			fmt.Fprint(w, *runs.Load())
		case strings.HasSuffix(r.URL.Path, "/status"):
			fmt.Fprint(w, `{"state":"pending","total_count":0}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	got, err := c.CommitCI(context.Background(), "o", "r", "abc", "ci-0", 1)
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 11, 6, 7, 15, 0, 0, time.UTC)
	if got.State != ChecksPending || !got.QueuedSince.Equal(want) {
		t.Fatalf("got %+v, want pending queued since %v", got, want)
	}

	// Once every run has started, nothing is queued.
	set(`{"total_count":1,"check_runs":[{"name":"test","status":"in_progress","started_at":"2026-11-06T07:20:00Z","app":{"id":2}}]}`)
	if got, err = c.CommitCI(context.Background(), "o", "r", "abc", "", 0); err != nil || !got.QueuedSince.IsZero() {
		t.Fatalf("got %+v, %v; want nothing queued", got, err)
	}
}

// Mergepace's own check is left out, so a cancelled run of it doesn't
// make CI stopped.
func TestCommitChecksSkipsOwnCheck(t *testing.T) {
	c := checksHost(t, []string{"cancelled"}, "success")
	got, err := c.CommitChecks(context.Background(), "o", "r", "abc", "ci-0", 1)
	if err != nil {
		t.Fatal(err)
	}
	if got != ChecksPassing {
		t.Fatalf("got %q, want passing", got)
	}
}

// "pending" is a concurrency-group wait, not a missing runner: only queued
// and requested runs count as waiting for one.
func TestCommitCIPendingIsNotQueued(t *testing.T) {
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/check-runs"):
			fmt.Fprint(w, `{"total_count":2,"check_runs":[
				{"name":"a","status":"pending","started_at":"2026-11-06T07:00:00Z","app":{"id":2}},
				{"name":"b","status":"requested","started_at":"2026-11-06T07:10:00Z","app":{"id":2}}]}`)
		default:
			fmt.Fprint(w, `{"state":"pending","total_count":0}`)
		}
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	got, err := c.CommitCI(context.Background(), "o", "r", "abc", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 11, 6, 7, 10, 0, 0, time.UTC)
	if !got.QueuedSince.Equal(want) {
		t.Fatalf("QueuedSince = %v, want %v (pending ignored)", got.QueuedSince, want)
	}
}

// #870: Mergepace's own check is never counted toward CI, whether the app
// is known or not; with the app known, a check of the same name from
// another app still counts (fail closed).
func TestCommitChecksOwnCheckByName(t *testing.T) {
	// checksHost names its runs ci-0, ci-1 … all made by app 1: ci-0 is a
	// test job still running, ci-1 the own check, marked failing.
	for _, tc := range []struct {
		name string
		app  int64
		want string
	}{
		{"app not known", 0, ChecksPending},
		{"app known", 1, ChecksPending},
		{"same name, another app", 2, ChecksFailing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := checksHost(t, []string{"", "failure"}, "")
			got, err := c.CommitChecks(context.Background(), "o", "r", "abc", "ci-1", tc.app)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// App ID 0 means no App is set: nothing is tied to it, so a check pinned to
// an app is another app's, while one with no app pinned counts as ours.
func TestAppIDZeroMeansNoApp(t *testing.T) {
	for _, tc := range []struct {
		id   int
		want string
	}{{0, Unpinned}, {5, OtherApp}} {
		srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.Contains(r.URL.Path, "/rules/branches/") {
				fmt.Fprintf(w, `[{"type":"required_status_checks","parameters":{"required_status_checks":[{"context":"mp","integration_id":%d}]}}]`, tc.id)
				return
			}
			if r.URL.Path == "/repos/o/r/branches/main" {
				fmt.Fprint(w, `{"name":"main","protected":false}`)
				return
			}
			http.NotFound(w, r)
		}))
		c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
		got, err := c.CheckRequired(context.Background(), "o", "r", "main", "mp", 0)
		srv.Close()
		if err != nil || got != tc.want {
			t.Errorf("integration_id %d, appID 0: got %q err=%v, want %q", tc.id, got, err, tc.want)
		}
	}
	pinned := map[string]any{"context": "mp", "integration_id": float64(5)}
	if isOurCheck(pinned, "mp", 0) {
		t.Error("a check pinned to app 5 counted as ours with appID 0")
	}
	if !isOurCheck(map[string]any{"context": "mp"}, "mp", 0) {
		t.Error("a check with no app pinned didn't count as ours with appID 0")
	}
}

// ciForHost is a fake GitHub for CommitCIFor: each read answers from its
// field, empty for the default (nothing; for branch, not protected), "500"
// for a server error, "plan" for the plan's refusal, "limit" for a rate
// limit's. A rate limit on the rules or the branch is answered only once
// the check runs, statuses and suites have been: those reads start
// together, and a limit seen first would refuse them before they are sent,
// so the answer would depend on which read the server took first.
type ciForHost struct {
	runs, statuses, suites, rules, branch string
	// reads, when set, counts the reads of the rules and of the branch.
	reads *atomic.Int32
	// noWait answers a "limit" at once, without waiting for the other
	// reads (the limit is then known before they are sent).
	noWait bool
	// all, when set, counts every read.
	all *atomic.Int32
}

func (h ciForHost) client(t *testing.T, now time.Time) *Client {
	t.Helper()
	// served is closed for each of the reads a rate limit waits for, once
	// answered.
	served := map[string]chan struct{}{"runs": make(chan struct{}), "statuses": make(chan struct{}), "suites": make(chan struct{})}
	onces := map[string]*sync.Once{"runs": new(sync.Once), "statuses": new(sync.Once), "suites": new(sync.Once)}
	done := func(read string) { onces[read].Do(func() { close(served[read]) }) }
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.all != nil {
			h.all.Add(1)
		}
		answer := func(s, def string) {
			switch s {
			case "":
				fmt.Fprint(w, def)
			case "500":
				http.Error(w, `{"message":"Server Error"}`, http.StatusInternalServerError)
			case "plan":
				http.Error(w, `{"message":"Upgrade to GitHub Pro or make this repository public to enable this feature."}`, http.StatusForbidden)
			case "limit":
				w.Header().Set("X-RateLimit-Remaining", "0")
				w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10))
				http.Error(w, `{"message":"API rate limit exceeded for installation."}`, http.StatusForbidden)
			default:
				fmt.Fprint(w, s)
			}
		}
		switch p := r.URL.Path; {
		case strings.HasSuffix(p, "/check-runs"):
			answer(h.runs, `{"total_count":0,"check_runs":[]}`)
			done("runs")
		case strings.HasSuffix(p, "/statuses"):
			answer(h.statuses, `[]`)
			done("statuses")
		case strings.HasSuffix(p, "/status"):
			// Read only when the statuses can't be: the combined state,
			// failing.
			answer("", `{"state":"failure","total_count":1}`)
		case strings.HasSuffix(p, "/check-suites"):
			answer(h.suites, `{"total_count":0,"check_suites":[]}`)
			done("suites")
		case p == "/repos/o/r/rules/branches/main":
			if h.reads != nil {
				h.reads.Add(1)
			}
			if !h.noWait {
				waitIfLimit(r, h.rules, served)
			}
			answer(h.rules, `[]`)
		case p == "/repos/o/r/branches/main":
			if h.reads != nil {
				h.reads.Add(1)
			}
			waitIfLimit(r, h.branch, served)
			answer(h.branch, `{"name":"main","protected":false}`)
		case strings.HasPrefix(p, "/apps/"):
			// #1754: the app of a status is known from the head's own
			// runs and suites; it is never looked up.
			t.Errorf("unexpected read %s", p)
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	return &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv), Now: func() time.Time { return now }}
}

// waitIfLimit holds a "limit" answer until the reads in served have been
// answered, or the request is given up (ciForHost).
func waitIfLimit(r *http.Request, answer string, served map[string]chan struct{}) {
	if answer != "limit" {
		return
	}
	for _, ch := range served {
		select {
		case <-ch:
		case <-r.Context().Done():
			return
		}
	}
}

// requires is a branch's rules requiring checks by name.
func requires(names ...string) string {
	var out []string
	for _, n := range names {
		out = append(out, `{"context":"`+n+`"}`)
	}
	return `[{"type":"required_status_checks","parameters":{"required_status_checks":[` + strings.Join(out, ",") + `]}}]`
}

// pinned is a branch's rules requiring check from the app app (#1754).
func pinned(check string, app int64) string {
	return fmt.Sprintf(`[{"type":"required_status_checks","parameters":{"required_status_checks":[{"context":%q,"integration_id":%d}]}}]`, check, app)
}

// protectedPinned is a branch whose classic protection requires check from
// the app app (#1754).
func protectedPinned(check string, app int64) string {
	return fmt.Sprintf(`{"protected":true,"protection":{"required_status_checks":{"enforcement_level":"everyone","contexts":[%q],"checks":[{"context":%q,"app_id":%d}]}}}`, check, check, app)
}

// appSuites is a head's finished check suites of the apps deploy-ci
// (15368) and other-ci (7), which name each app's slug (#1754).
func appSuites() string {
	return `{"total_count":2,"check_suites":[{"status":"completed","app":{"id":15368,"slug":"deploy-ci"}},{"status":"completed","app":{"id":7,"slug":"other-ci"}}]}`
}

// runFrom is green check runs named name, one from each of apps.
// cancelledCI is one cancelled check run named "ci" that ended at end
// (RFC 3339; "" leaves completed_at out).
func cancelledCI(end string) string {
	completed := ""
	if end != "" {
		completed = fmt.Sprintf(`,"completed_at":%q`, end)
	}
	return fmt.Sprintf(`{"total_count":1,"check_runs":[{"name":"ci","status":"completed","conclusion":"cancelled"%s,"app":{"id":2}}]}`, completed)
}

// CommitCI reads the combined status's list too: a newer green status of
// a cancelled check run's name outweighs it, an older one doesn't, and a
// pending one keeps CI pending.
func TestCommitCIStatusOutweighsStopped(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, statusAt, state, want string
	}{
		{"newer success", "2026-12-04T10:00:00Z", "success", ChecksPassing},
		{"older success", "2026-12-04T08:00:00Z", "success", ChecksStopped},
		{"newer pending", "2026-12-04T10:00:00Z", "pending", ChecksPending},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/check-runs"):
					fmt.Fprint(w, cancelledCI("2026-12-04T09:00:00Z"))
				case strings.HasSuffix(r.URL.Path, "/status"):
					fmt.Fprintf(w, `{"state":%q,"total_count":1,"statuses":[{"context":"ci","state":%q,"created_at":%q}]}`, tc.state, tc.state, tc.statusAt)
				default:
					http.NotFound(w, r)
				}
			}))
			c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
			got, err := c.CommitChecks(context.Background(), "o", "r", "abc", "", 0)
			if err != nil || got != tc.want {
				t.Fatalf("got %q, %v; want %s", got, err, tc.want)
			}
		})
	}
}

func runFrom(name string, apps ...int64) string {
	var runs []string
	for _, a := range apps {
		runs = append(runs, fmt.Sprintf(`{"name":%q,"status":"completed","conclusion":"success","app":{"id":%d}}`, name, a))
	}
	return fmt.Sprintf(`{"total_count":%d,"check_runs":[%s]}`, len(runs), strings.Join(runs, ","))
}

// #1632: CI for a merge counts only when the base branch's required checks
// are on the head and green, no check suite is still running, and no
// status from the pull request's people or agents made it green.
func TestCommitCIFor(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) string { return now.Add(d).Format(time.RFC3339) }
	green := `{"total_count":1,"check_runs":[{"name":"test","status":"completed","conclusion":"success","app":{"id":2}}]}`
	suite := func(status string, age time.Duration, runs, app int) string {
		return fmt.Sprintf(`{"total_count":1,"check_suites":[{"status":%q,"created_at":%q,"latest_check_runs_count":%d,"app":{"id":%d}}]}`, status, at(-age), runs, app)
	}
	status := func(name, state, by string, age time.Duration) string {
		return fmt.Sprintf(`{"context":%q,"state":%q,"created_at":%q,"creator":{"login":%q}}`, name, state, at(-age), by)
	}
	list := func(s ...string) string { return "[" + strings.Join(s, ",") + "]" }
	untrusted := []string{"Author", "builder-bot"}
	for _, tc := range []struct {
		name string
		h    ciForHost
		want string
	}{
		{"all green", ciForHost{runs: green, rules: requires("test", "ci-0")}, ChecksPassing},
		{"required check with no run yet", ciForHost{runs: green, rules: requires("test", "e2e")}, ChecksPending},
		{"classic protection requires one not made yet", ciForHost{runs: green,
			branch: `{"protected":true,"protection":{"required_status_checks":{"enforcement_level":"everyone","contexts":["test","deploy"]}}}`}, ChecksPending},
		{"required checks can't be read", ciForHost{runs: green, rules: "500"}, ChecksPending},
		{"branch can't be read", ciForHost{runs: green, branch: "500"}, ChecksPending},
		{"protection not shown", ciForHost{runs: green, branch: `{"protected":true}`}, ChecksPending},
		{"plan has no rules", ciForHost{runs: green, rules: "plan"}, ChecksPassing},
		// #1869: without rulesets, classic protection still counts.
		{"plan has no rules, protection requires one not made yet", ciForHost{runs: green, rules: "plan",
			branch: `{"protected":true,"protection":{"required_status_checks":{"enforcement_level":"everyone","contexts":["test","deploy"]}}}`}, ChecksPending},
		{"plan has no rules, protection pin met", ciForHost{runs: runFrom("test", 15368), rules: "plan",
			branch: protectedPinned("test", 15368)}, ChecksPassing},
		{"plan has no rules, protection pin not met", ciForHost{runs: runFrom("test", 7), rules: "plan",
			branch: protectedPinned("test", 15368)}, ChecksPending},
		{"required checks rate limited", ciForHost{runs: runFrom("test", 15368), rules: "limit"}, ChecksPending},
		{"branch rate limited", ciForHost{runs: runFrom("test", 15368), branch: "limit"}, ChecksPending},
		{"required check as a trusted status", ciForHost{runs: green, rules: requires("deploy"),
			statuses: list(status("deploy", "success", "deploy-ci[bot]", time.Minute))}, ChecksPassing},
		{"suite in progress", ciForHost{runs: green, suites: suite("in_progress", time.Hour, 0, 3)}, ChecksPending},
		{"suite queued with runs", ciForHost{runs: green, suites: suite("queued", time.Hour, 2, 3)}, ChecksPending},
		{"empty suite queued 5 minutes", ciForHost{runs: green, suites: suite("queued", 5*time.Minute, 0, 3)}, ChecksPending},
		{"empty suite queued 15 minutes", ciForHost{runs: green, suites: suite("queued", 15*time.Minute, 0, 3)}, ChecksPassing},
		{"own suite running", ciForHost{runs: green, suites: suite("in_progress", time.Hour, 1, 1)}, ChecksPassing},
		{"suites can't be read", ciForHost{runs: green, suites: "500"}, ChecksPending},
		{"failure overwritten by the author's success", ciForHost{runs: green,
			statuses: list(status("other-ci", "success", "author", time.Minute), status("other-ci", "failure", "other-ci[bot]", time.Hour))}, ChecksFailing},
		{"failure overwritten by an agent's success", ciForHost{runs: green,
			statuses: list(status("other-ci", "success", "Builder-Bot", time.Minute), status("other-ci", "failure", "other-ci[bot]", time.Hour))}, ChecksFailing},
		{"agent's success named like a required check", ciForHost{runs: green, rules: requires("deploy"),
			statuses: list(status("deploy", "success", "builder-bot", time.Minute))}, ChecksPending},
		{"agent's failure", ciForHost{runs: green, statuses: list(status("lint", "failure", "builder-bot", time.Minute))}, ChecksFailing},
		{"newer trusted success wins", ciForHost{runs: green,
			statuses: list(status("other-ci", "success", "other-ci[bot]", time.Minute), status("other-ci", "failure", "other-ci[bot]", time.Hour))}, ChecksPassing},
		{"statuses can't be read: the combined failure counts", ciForHost{runs: green, statuses: "500"}, ChecksFailing},
		// #1754: a required check pinned to an app counts only from it.
		{"pinned by a ruleset, only another app's run green", ciForHost{runs: runFrom("test", 7), rules: pinned("test", 15368)}, ChecksPending},
		{"pinned by a ruleset, its app's run green", ciForHost{runs: runFrom("test", 15368), rules: pinned("test", 15368)}, ChecksPassing},
		{"pinned by a ruleset, both apps' runs green", ciForHost{runs: runFrom("test", 7, 15368), rules: pinned("test", 15368)}, ChecksPassing},
		{"pinned by protection, only another app's run green", ciForHost{runs: runFrom("test", 7), branch: protectedPinned("test", 15368)}, ChecksPending},
		{"pinned by protection, its app's run green", ciForHost{runs: runFrom("test", 15368), branch: protectedPinned("test", 15368)}, ChecksPassing},
		{"pinned by protection to any source (-1)", ciForHost{runs: runFrom("test", 7), branch: protectedPinned("test", -1)}, ChecksPassing},
		{"pinned check given as a status by its app (known from its suite)", ciForHost{runs: green, rules: pinned("deploy", 15368),
			suites: appSuites(), statuses: list(status("deploy", "success", "Deploy-CI[bot]", time.Minute))}, ChecksPassing},
		{"pinned check given as a status by its app (known from its run)", ciForHost{rules: pinned("deploy", 15368),
			runs:     `{"total_count":1,"check_runs":[{"name":"build","status":"completed","conclusion":"success","app":{"id":15368,"slug":"deploy-ci"}}]}`,
			statuses: list(status("deploy", "success", "deploy-ci[bot]", time.Minute))}, ChecksPassing},
		{"pinned check given as a status by another app", ciForHost{runs: green, rules: pinned("deploy", 15368),
			suites: appSuites(), statuses: list(status("deploy", "success", "other-ci[bot]", time.Minute))}, ChecksPending},
		{"pinned check given as a status by a person", ciForHost{runs: green, rules: pinned("deploy", 15368),
			suites: appSuites(), statuses: list(status("deploy", "success", "deploy-ci", time.Minute))}, ChecksPending},
		{"pinned check given as a status by an app not on the head", ciForHost{runs: green, rules: pinned("deploy", 15368),
			statuses: list(status("deploy", "success", "deploy-ci[bot]", time.Minute))}, ChecksPending},
		{"protection name only in contexts, another app's run green", ciForHost{runs: runFrom("test", 7),
			branch: `{"protected":true,"protection":{"required_status_checks":{"enforcement_level":"everyone","contexts":["test"],"checks":[]}}}`}, ChecksPassing},
		{"protection name only in contexts, no run", ciForHost{runs: runFrom("build", 7),
			branch: `{"protected":true,"protection":{"required_status_checks":{"enforcement_level":"everyone","contexts":["test"],"checks":[]}}}`}, ChecksPending},
		// Only the newest status that counts is kept per name: an older
		// green one from the pinned app behind a newer green one from
		// another app leaves the check pending (stricter than GitHub).
		{"pinned app's status behind another app's newer one", ciForHost{runs: green, rules: pinned("deploy", 15368),
			suites: appSuites(), statuses: list(status("deploy", "success", "other-ci[bot]", time.Minute), status("deploy", "success", "deploy-ci[bot]", time.Hour))}, ChecksPending},
		{"protection name only in contexts, from any app", ciForHost{runs: runFrom("test", 7),
			branch: `{"protected":true,"protection":{"required_status_checks":{"enforcement_level":"everyone","contexts":["test","deploy"],"checks":[{"context":"deploy","app_id":15368}]}}}`,
			suites: appSuites(), statuses: list(status("deploy", "success", "deploy-ci[bot]", time.Minute))}, ChecksPassing},
		{"pinned by a ruleset to any source (-1)", ciForHost{runs: runFrom("test", 7), rules: pinned("test", -1)}, ChecksPassing},
		{"pinned to two apps, one green", ciForHost{runs: runFrom("test", 7), rules: pinned("test", 7),
			branch: protectedPinned("test", 15368)}, ChecksPending},
		{"pinned to two apps, both green", ciForHost{runs: runFrom("test", 7, 15368), rules: pinned("test", 7),
			branch: protectedPinned("test", 15368)}, ChecksPassing},
		{"own check required from Mergepace's app", ciForHost{runs: runFrom("test", 7), rules: pinned("ci-0", 1)}, ChecksPassing},
		{"own check's name required from another app", ciForHost{runs: runFrom("test", 7), rules: pinned("ci-0", 99)}, ChecksPending},
		{"unpinned check from any app", ciForHost{runs: runFrom("test", 7), rules: requires("test")}, ChecksPassing},
		{"required unpinned and pinned: another app's run green", ciForHost{runs: runFrom("test", 7), rules: requires("test"),
			branch: protectedPinned("test", 15368)}, ChecksPending},
		{"pinned check's rules can't be read", ciForHost{runs: runFrom("test", 15368), rules: "500"}, ChecksPending},
		// #1755: a 403 on the rules (a plan without rulesets) still reads
		// classic protection; a check it requires that isn't on the head
		// leaves CI pending (fail closed), not "nothing required".
		{"plan has no rules, protection pins one not on the head", ciForHost{runs: green, rules: "plan",
			branch: protectedPinned("deploy", 15368)}, ChecksPending},
		// A status state GitHub doesn't document (a "cancelled" context)
		// counts as failing; a cancelled check run as stopped.
		{"cancelled status context", ciForHost{runs: green, statuses: list(status("lint", "cancelled", "other-ci[bot]", time.Minute))}, ChecksFailing},
		{"cancelled check run", ciForHost{runs: `{"total_count":1,"check_runs":[{"name":"test","status":"completed","conclusion":"cancelled","app":{"id":2}}]}`}, ChecksStopped},
		// A commit status counts like a check run of its name: a newer
		// green "ci" status outweighs an older cancelled "ci" check run.
		{"newer green status outweighs a cancelled run", ciForHost{runs: cancelledCI(at(-time.Hour)),
			statuses: list(status("ci", "success", "jenkins[bot]", time.Minute))}, ChecksPassing},
		{"older green status leaves the run stopped", ciForHost{runs: cancelledCI(at(-time.Hour)),
			statuses: list(status("ci", "success", "jenkins[bot]", 2*time.Hour))}, ChecksStopped},
		{"green status of another name leaves the run stopped", ciForHost{runs: cancelledCI(at(-time.Hour)),
			statuses: list(status("lint", "success", "jenkins[bot]", time.Minute))}, ChecksStopped},
		{"agent's newer green status doesn't count", ciForHost{runs: cancelledCI(at(-time.Hour)),
			statuses: list(status("ci", "success", "builder-bot", time.Minute))}, ChecksStopped},
		{"newer pending status: pending, not stopped", ciForHost{runs: cancelledCI(at(-time.Hour)),
			statuses: list(status("ci", "pending", "jenkins[bot]", time.Minute))}, ChecksPending},
		{"cancelled run with no end time stays stopped", ciForHost{runs: cancelledCI(""),
			statuses: list(status("ci", "success", "jenkins[bot]", time.Minute))}, ChecksStopped},
		{"failing run", ciForHost{runs: `{"total_count":1,"check_runs":[{"name":"test","status":"completed","conclusion":"failure","app":{"id":2}}]}`,
			rules: requires("test")}, ChecksFailing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := tc.h.client(t, now).CommitCIFor(context.Background(), "o", "r", "abc", "ci-0", 1, "main", untrusted, nil)
			if err != nil || got.State != tc.want {
				t.Fatalf("got %+v, %v; want %s", got, err, tc.want)
			}
			// #2221: a plan without rulesets still reads classic
			// protection: what it requires is known, not unread.
			if tc.h.rules == "plan" && (got.RequiredUnread || got.RequiredRateLimited) {
				t.Fatalf("got %+v; want classic protection read", got)
			}
		})
	}
}

// #5884: a ci.trusted_statuses pair lets a success count from an account
// that made commits in the pull request (self-hosted CI posting with the
// agents' account), only for that status name and account; nothing else
// changes, and a list Mergepace can't read trusts none.
func TestCommitCIForTrustedStatuses(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 5, 13, 0, 0, 0, time.UTC)
	status := func(name, state, by string, id int64) string {
		return fmt.Sprintf(`{"context":%q,"state":%q,"created_at":%q,"creator":{"login":%q,"id":%d}}`, name, state, now.Add(-time.Minute).Format(time.RFC3339), by, id)
	}
	green := `{"total_count":1,"check_runs":[{"name":"test","status":"completed","conclusion":"success","app":{"id":2}}]}`
	pair := func(name, by string, id int64) []config.TrustedStatus {
		return []config.TrustedStatus{{Name: name, By: by, ByID: id}}
	}
	// octo-owner opened the pull request and made its commits.
	untrusted := []string{"octo-owner", "builder-bot"}
	for _, tc := range []struct {
		name     string
		statuses string
		rules    string
		trusted  []config.TrustedStatus
		want     string
	}{
		{"listed pair counts", "[" + status("ci", "success", "octo-owner", 42) + "]", requires("ci"), pair("ci", "octo-owner", 0), ChecksPassing},
		{"listed pair, account in another case", "[" + status("ci", "success", "Octo-owner", 42) + "]", requires("ci"), pair("ci", "octo-owner", 0), ChecksPassing},
		{"listed pair with its account ID", "[" + status("ci", "success", "octo-owner", 42) + "]", requires("ci"), pair("ci", "octo-owner", 42), ChecksPassing},
		{"another account ID under the login", "[" + status("ci", "success", "octo-owner", 7) + "]", requires("ci"), pair("ci", "octo-owner", 42), ChecksPending},
		{"empty list", "[" + status("ci", "success", "octo-owner", 42) + "]", requires("ci"), nil, ChecksPending},
		{"another status name", "[" + status("ci", "success", "octo-owner", 42) + "]", requires("ci"), pair("lint", "octo-owner", 0), ChecksPending},
		{"another account", "[" + status("ci", "success", "octo-owner", 42) + "]", requires("ci"), pair("ci", "jenkins", 0), ChecksPending},
		{"another commit author's success", "[" + status("ci", "success", "builder-bot", 9) + "]", requires("ci"), pair("ci", "octo-owner", 0), ChecksPending},
		{"same account, a status not listed", "[" + status("ci", "success", "octo-owner", 42) + "," + status("deploy", "success", "octo-owner", 42) + "]",
			requires("ci", "deploy"), pair("ci", "octo-owner", 0), ChecksPending},
		{"failing status from the pair", "[" + status("ci", "failure", "octo-owner", 42) + "]", requires("ci"), pair("ci", "octo-owner", 0), ChecksFailing},
		{"pending status from the pair", "[" + status("ci", "pending", "octo-owner", 42) + "]", requires("ci"), pair("ci", "octo-owner", 0), ChecksPending},
		{"list it can't read", "[" + status("ci", "success", "octo-owner", 42) + "]", requires("ci"),
			[]config.TrustedStatus{{Name: "ci", By: "octo-owner"}, {Name: "ci", By: "not an account"}}, ChecksPending},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := ciForHost{runs: green, statuses: tc.statuses, rules: tc.rules}
			got, err := h.client(t, now).CommitCIFor(context.Background(), "o", "r", "abc", "ci-0", 1, "main", untrusted, tc.trusted)
			if err != nil || got.State != tc.want {
				t.Fatalf("got %+v, %v; want %s", got, err, tc.want)
			}
		})
	}
}

// #5963: the CI read notes the green statuses dropped only for who posted
// them (an untrusted account no pair names), with name and account, and
// those a ci.trusted_statuses pair let count; from the statuses it read
// anyway, so it makes no other call.
func TestCommitCIForNotesDroppedStatuses(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 6, 7, 0, 0, 0, time.UTC)
	status := func(name, state, by string, id int64, age time.Duration) string {
		return fmt.Sprintf(`{"context":%q,"state":%q,"created_at":%q,"creator":{"login":%q,"id":%d}}`, name, state, now.Add(-age).Format(time.RFC3339), by, id)
	}
	green := `{"total_count":1,"check_runs":[{"name":"test","status":"completed","conclusion":"success","app":{"id":2}}]}`
	untrusted := []string{"octo-owner", "builder-bot"}
	statuses := "[" + strings.Join([]string{
		status("ci", "success", "Octo-owner", 42, time.Minute),                       // dropped: a commit author's
		status("ci", "success", "builder-bot", 9, time.Hour),                         // older: not what decided "ci"
		status("deploy", "success", "octo-owner", 42, time.Minute),                   // kept by a trusted pair
		status("lint", "success", "jenkins", 5, time.Minute),                         // counts: not a commit author
		status("e2e", "failure", "builder-bot", 9, time.Minute),                      // a failure counts from anyone
		status("docs", "success", "jenkins", 5, time.Minute),                         // newest counts...
		status("docs", "success", "builder-bot", 9, 2*time.Minute),                   // ...so this older one isn't noted
		`{"context":"nobody","state":"success","created_at":"2026-12-06T06:59:00Z"}`, // names no account
	}, ",") + "]"
	var reads atomic.Int32
	h := ciForHost{runs: green, statuses: statuses, all: &reads}
	trusted := []config.TrustedStatus{{Name: "deploy", By: "octo-owner", ByID: 42}}
	got, err := h.client(t, now).CommitCIFor(context.Background(), "o", "r", "abc", "ci-0", 1, "main", untrusted, trusted)
	if err != nil {
		t.Fatal(err)
	}
	if want := []StatusAccount{{Name: "ci", Login: "Octo-owner", ID: 42}}; !reflect.DeepEqual(got.DroppedStatuses, want) {
		t.Fatalf("dropped %+v, want %+v", got.DroppedStatuses, want)
	}
	if want := []StatusAccount{{Name: "deploy", Login: "octo-owner", ID: 42}}; !reflect.DeepEqual(got.TrustedStatuses, want) {
		t.Fatalf("trusted %+v, want %+v", got.TrustedStatuses, want)
	}
	if !got.StatusesAllRead {
		t.Fatal("every status was read")
	}
	// The check runs, statuses, check suites, the base's rules and the
	// branch: the same five reads as without noting anything.
	if n := reads.Load(); n != 5 {
		t.Fatalf("%d reads, want 5", n)
	}

	// Statuses it can't read: nothing noted, and not all read.
	h = ciForHost{runs: green, statuses: "500"}
	got, err = h.client(t, now).CommitCIFor(context.Background(), "o", "r", "abc", "ci-0", 1, "main", untrusted, trusted)
	if err != nil || got.DroppedStatuses != nil || got.TrustedStatuses != nil || got.StatusesAllRead {
		t.Fatalf("unread: %+v, %v", got, err)
	}
}

// #1754: with Mergepace's own app not known (skipApp 0, a plain token),
// its check name is skipped whatever app it is pinned to: that app may be
// the one Mergepace posts its check with, and the check isn't on the head
// yet while Mergepace decides.
func TestCommitCIForOwnCheckNoApp(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		rules, want string
	}{
		{requires("ci-0"), ChecksPassing},
		{pinned("ci-0", 99), ChecksPassing},
		// Only the own check's name is skipped: another check pinned to
		// another app still has to come from it.
		{pinned("test", 99), ChecksPending},
		{pinned("test", 7), ChecksPassing},
	} {
		c := ciForHost{runs: runFrom("test", 7), rules: tc.rules}.client(t, now)
		if got, err := c.CommitCIFor(context.Background(), "o", "r", "abc", "ci-0", 0, "main", nil, nil); err != nil || got.State != tc.want {
			t.Errorf("rules %s: got %+v, %v; want %s", tc.rules, got, err, tc.want)
		}
	}
}

// #1632: with no base branch known, what it requires isn't known either;
// nothing is read for it (#1755).
func TestCommitCIForNoBase(t *testing.T) {
	t.Parallel()
	var reads atomic.Int32
	c := ciForHost{runs: `{"total_count":0,"check_runs":[]}`, reads: &reads}.client(t, time.Now())
	if got, err := c.CommitCIFor(context.Background(), "o", "r", "abc", "ci-0", 1, "", nil, nil); err != nil || got.State != ChecksPending || got.RequiredUnread {
		t.Fatalf("got %+v, %v; want pending", got, err)
	}
	if n := reads.Load(); n != 0 {
		t.Errorf("read the rules or branch %d times with no base, want none", n)
	}
}

// #1755: which checks a base requires is read once a minute per
// repository and branch, not for every decision; a failed read isn't kept
// and says so (RequiredUnread).
func TestCommitCIForKeepsRequired(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	var reads atomic.Int32
	c := ciForHost{runs: runFrom("test", 7), rules: requires("test"), reads: &reads}.client(t, now)
	c.Now = func() time.Time { return now }
	ask := func() CI {
		t.Helper()
		got, err := c.CommitCIFor(context.Background(), "o", "r", "abc", "ci-0", 1, "main", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	for i := 0; i < 3; i++ {
		if got := ask(); got.State != ChecksPassing || got.RequiredUnread {
			t.Fatalf("read %d: got %+v, want passing", i, got)
		}
	}
	if n := reads.Load(); n != 2 { // the rules and the branch, once
		t.Fatalf("%d reads of the rules and branch, want 2", n)
	}
	now = now.Add(requiredTTL)
	ask()
	if n := reads.Load(); n != 4 {
		t.Fatalf("%d reads after a minute, want 4", n)
	}

	var failed atomic.Int32
	c = ciForHost{runs: runFrom("test", 7), rules: "500", reads: &failed}.client(t, now)
	c.Now = func() time.Time { return now }
	var afterFirst int32
	for i := 0; i < 2; i++ {
		if got := ask(); got.State != ChecksPending || !got.RequiredUnread {
			t.Fatalf("unreadable rules: got %+v, want pending and RequiredUnread", got)
		}
		if i == 0 {
			afterFirst = failed.Load()
		}
	}
	// The failure isn't kept: the second ask reads the rules again. Counted
	// per ask, not per request, since a retried failing read sends several.
	if failed.Load() == afterFirst {
		t.Fatalf("%d reads of failing rules, the second ask read none: a failure was kept", afterFirst)
	}
}

// #2221: a rate limit on reading which checks the base requires leaves CI
// pending and says so (RequiredRateLimited), not RequiredUnread, which
// points at the App's permissions; any other failure is RequiredUnread.
func TestCommitCIForRequiredRateLimited(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name          string
		h             ciForHost
		unread, limit bool
	}{
		{"rules rate limited", ciForHost{runs: runFrom("test", 7), rules: "limit"}, false, true},
		{"branch rate limited", ciForHost{runs: runFrom("test", 7), branch: "limit"}, false, true},
		{"rules can't be read", ciForHost{runs: runFrom("test", 7), rules: "500"}, true, false},
		{"branch can't be read", ciForHost{runs: runFrom("test", 7), branch: "500"}, true, false},
		{"protection not shown", ciForHost{runs: runFrom("test", 7), branch: `{"protected":true}`}, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := tc.h.client(t, now).CommitCIFor(context.Background(), "o", "r", "abc", "ci-0", 1, "main", nil, nil)
			if err != nil || got.State != ChecksPending || got.RequiredUnread != tc.unread || got.RequiredRateLimited != tc.limit {
				t.Fatalf("got %+v, %v; want pending, RequiredUnread %v, RequiredRateLimited %v", got, err, tc.unread, tc.limit)
			}
		})
	}
}

// #5185: a rate-limited rules answer that comes before the check runs are
// read makes the gate refuse that read; the answer is still pending with
// the limit named, whatever order the reads finish in.
func TestCommitCIForRulesLimitedFirst(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	c := ciForHost{runs: runFrom("test", 15368), rules: "limit", noWait: true}.client(t, now)
	// The rules answer comes first: the limit is known before CommitCIFor
	// sends any read.
	if _, err := c.requiredCheckApps(context.Background(), "o", "r", "main"); err == nil {
		t.Fatal("rules read: want the rate limit error")
	}
	got, err := c.CommitCIFor(context.Background(), "o", "r", "abc", "ci-0", 1, "main", nil, nil)
	if err != nil || got.State != ChecksPending || !got.RequiredRateLimited {
		t.Fatalf("got %+v, %v; want pending, RequiredRateLimited", got, err)
	}
}

// #1755: the kept answers stay bounded (the organization-fair eviction is
// in review_lru_test.go).
func TestRequiredStateBounded(t *testing.T) {
	t.Parallel()
	var r requiredState
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	for i := 0; i < requiredCacheMax; i++ {
		r.put(fmt.Sprintf("h\x00o/r%d\x00main", i), nil, now.Add(time.Duration(i)*time.Millisecond))
	}
	r.put("h\x00o/new\x00main", nil, now.Add(time.Second))
	if n := r.lru().Len(); n != requiredCacheMax {
		t.Fatalf("%d kept, want %d", n, requiredCacheMax)
	}
	if _, ok := r.get("h\x00o/r0\x00main", now.Add(time.Second)); ok {
		t.Error("the oldest answer is still kept")
	}
	if _, ok := r.get("h\x00o/new\x00main", now.Add(time.Second)); !ok {
		t.Error("the newest answer isn't kept")
	}
	if _, ok := r.get("h\x00o/new\x00main", now.Add(2*requiredTTL)); ok {
		t.Error("a stale answer is still given")
	}
}

// #1632: more than ciPages pages of statuses aren't all read, so not green.
func TestCommitCIForTooManyStatuses(t *testing.T) {
	t.Parallel()
	var page []string
	for i := 0; i < 100; i++ {
		page = append(page, fmt.Sprintf(`{"context":"s%d","state":"success","creator":{"login":"ci[bot]"}}`, i))
	}
	c := ciForHost{statuses: "[" + strings.Join(page, ",") + "]"}.client(t, time.Now())
	if got, err := c.CommitCIFor(context.Background(), "o", "r", "abc", "ci-0", 1, "main", nil, nil); err != nil || got.State != ChecksPending {
		t.Fatalf("got %+v, %v; want pending", got, err)
	}
}

// #1902: a required check pinned to an app that has no green run of it is
// listed in CI.WaitsOnApp, with the app's slug and name when it shows on
// the head; CI stays pending as before.
func TestCommitCIForWaitsOnApp(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	otherGreen := `{"total_count":1,"check_runs":[{"name":"test","status":"completed","conclusion":"success","app":{"id":7,"slug":"other-ci","name":"Other CI"}}]}`
	many := func() string {
		var rules []string
		for i := 0; i < maxFailedChecks+3; i++ {
			rules = append(rules, fmt.Sprintf(`{"context":"c%02d","integration_id":15368}`, i))
		}
		return `[{"type":"required_status_checks","parameters":{"required_status_checks":[` + strings.Join(rules, ",") + `]}}]`
	}
	for _, tc := range []struct {
		name     string
		h        ciForHost
		want     []PinnedWait
		more     bool
		wantLen  int
		wantPend bool
	}{
		{"other app's run green, pinned app has a suite", ciForHost{runs: otherGreen, rules: pinned("test", 15368),
			suites: `{"total_count":1,"check_suites":[{"status":"completed","app":{"id":15368,"slug":"deploy-ci","name":"Deploy CI"}}]}`},
			[]PinnedWait{{Check: "test", AppID: 15368, App: "deploy-ci", AppName: "Deploy CI"}}, false, 1, true},
		{"pinned app has a run on the head", ciForHost{rules: pinned("test", 7),
			runs: `{"total_count":2,"check_runs":[{"name":"test","status":"completed","conclusion":"success","app":{"id":2}},{"name":"build","status":"completed","conclusion":"success","app":{"id":7,"slug":"other-ci","name":"Other CI"}}]}`},
			[]PinnedWait{{Check: "test", AppID: 7, App: "other-ci", AppName: "Other CI"}}, false, 1, true},
		{"pinned app hasn't reported", ciForHost{runs: otherGreen, rules: pinned("test", 15368)},
			[]PinnedWait{{Check: "test", AppID: 15368}}, false, 1, true},
		{"pinned app's run is green", ciForHost{runs: runFrom("test", 15368), rules: pinned("test", 15368)}, nil, false, 0, false},
		{"unpinned check", ciForHost{runs: otherGreen, rules: requires("test")}, nil, false, 0, false},
		{"unpinned check not on the head", ciForHost{runs: otherGreen, rules: requires("deploy")}, nil, false, 0, true},
		{"capped", ciForHost{runs: otherGreen, rules: many()}, nil, true, maxFailedChecks, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := tc.h.client(t, now).CommitCIFor(context.Background(), "o", "r", "abc", "ci-0", 1, "main", nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if (got.State == ChecksPending) != tc.wantPend {
				t.Fatalf("State %s, want pending %v", got.State, tc.wantPend)
			}
			if len(got.WaitsOnApp) != tc.wantLen || got.WaitsOnAppMore != tc.more {
				t.Fatalf("got %+v, want %d waits, more %v", got.WaitsOnApp, tc.wantLen, tc.more)
			}
			if tc.want != nil && !reflect.DeepEqual(got.WaitsOnApp, tc.want) {
				t.Fatalf("got %+v, want %+v", got.WaitsOnApp, tc.want)
			}
			if tc.name == "capped" && got.WaitsOnApp[0].Check != "c00" {
				t.Fatalf("first %+v, want c00", got.WaitsOnApp[0])
			}
		})
	}
}
