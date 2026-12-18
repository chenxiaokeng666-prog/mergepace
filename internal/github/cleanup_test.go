package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
)

func TestCleanupOnlyJobs(t *testing.T) {
	step := func(name, conclusion string) string {
		return fmt.Sprintf(`{"name":%q,"status":"completed","conclusion":%q}`, name, conclusion)
	}
	job := func(conclusion string, steps ...string) string {
		return fmt.Sprintf(`{"status":"completed","conclusion":%q,"steps":[%s]}`, conclusion, strings.Join(steps, ","))
	}
	cases := []struct {
		name string
		jobs string
		want bool
	}{
		{"post step failed", job("failure", step("Run actions/setup-go", "success"), step("Run tests", "success"), step("Post Run actions/setup-go", "failure")), true},
		{"complete job failed", job("failure", step("Run tests", "success"), step("Complete job", "failure")), true},
		{"test failed too", job("failure", step("Run actions/setup-go", "success"), step("Run tests", "failure"), step("Post Run actions/setup-go", "failure")), false},
		{"test failed only", job("failure", step("Run actions/setup-go", "success"), step("Run tests", "failure"), step("Post Run actions/setup-go", "success")), false},
		{"nothing ran but post", job("failure", step("Post Run actions/setup-go", "failure")), false},
		{"no failed step", job("failure", step("Run tests", "success")), false},
		{"post step cancelled", job("failure", step("Run x", "success"), step("Run tests", "success"), step("Post Run x", "cancelled")), false},
		{"other job passed", job("success", step("a", "success")) + "," + job("failure", step("Run x", "success"), step("Run tests", "success"), step("Post Run x", "failure")), true},
		{"no failed job", job("success", step("a", "success")), false},
		// A step the workflow itself names "Post ...": a real failure.
		{"own post step failed", job("failure", step("Run tests", "success"), step("Post coverage", "failure")), false},
		{"own post step, other name", job("failure", step("Run tests", "success"), step("Post Run tests twice", "failure")), false},
		// GitHub's post steps come after the step they tidy up after.
		{"post before its step", job("failure", step("Post Run x", "failure"), step("Run x", "success")), false},
		{"own post step passed", job("failure", step("Run x", "success"), step("Post results", "success"), step("Post Run x", "failure")), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var jobs []cleanupJob
			body := `{"jobs":[` + tc.jobs + `]}`
			var page struct {
				Jobs []cleanupJob `json:"jobs"`
			}
			if err := json.Unmarshal([]byte(body), &page); err != nil {
				t.Fatal(err)
			}
			jobs = page.Jobs
			if got := cleanupOnly(jobs); got != tc.want {
				t.Errorf("cleanupOnly = %v, want %v", got, tc.want)
			}
		})
	}
}

// cleanupHost is a fake GitHub for CleanupOnly: check is the second
// check-run's name, app and slug; status the combined status (empty: no
// statuses); attempt the failed run's run_attempt. It records the jobs
// path read.
type cleanupHost struct {
	check, slug, status string
	app, attempt        int
	jobsPath            string
	reads               int // check-runs and status reads
	runsRead            int // actions/runs reads
}

func (h *cleanupHost) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case strings.HasSuffix(r.URL.Path, "/check-runs"):
		h.reads++
		fmt.Fprintf(w, `{"total_count":2,"check_runs":[{"name":"test","status":"completed","conclusion":"failure","app":{"id":15368,"slug":"github-actions"}},{"name":%q,"status":"completed","conclusion":"failure","app":{"id":%d,"slug":%q}}]}`, h.check, h.app, h.slug)
	case strings.HasSuffix(r.URL.Path, "/status"):
		h.reads++
		if h.status == "" {
			fmt.Fprint(w, `{"state":"pending","total_count":0}`)
			return
		}
		fmt.Fprintf(w, `{"state":%q,"total_count":1}`, h.status)
	case strings.HasSuffix(r.URL.Path, "/actions/runs"):
		h.runsRead++
		fmt.Fprintf(w, `{"total_count":1,"workflow_runs":[{"id":7,"status":"completed","conclusion":"failure","run_attempt":%d}]}`, h.attempt)
	case strings.HasSuffix(r.URL.Path, "/jobs"):
		h.jobsPath = r.URL.Path
		fmt.Fprint(w, `{"total_count":1,"jobs":[{"status":"completed","conclusion":"failure","steps":[
			{"name":"Run actions/setup-go","status":"completed","conclusion":"success"},
			{"name":"Test","status":"completed","conclusion":"success"},
			{"name":"Post Run actions/setup-go","status":"completed","conclusion":"failure"}]}]}`)
	default:
		http.NotFound(w, r)
	}
}

func TestClientCleanupOnly(t *testing.T) {
	cases := []struct {
		name, slug, check, status string
		app, attempt              int
		want                      bool
		jobs                      string
	}{
		{"actions", "github-actions", "test", "", 15368, 1, true, "/repos/o/r/actions/runs/7/attempts/1/jobs"},
		{"attempt not known", "github-actions", "test", "", 15368, 0, true, "/repos/o/r/actions/runs/7/jobs"},
		{"other CI failing", "circleci", "test", "", 99, 1, false, ""},
		{"own check red", "mergepace", "Mergepace merge rules", "", 42, 1, true, "/repos/o/r/actions/runs/7/attempts/1/jobs"},
		{"same name, other app", "other", "Mergepace merge rules", "", 7, 1, false, ""},
		{"statuses pass", "github-actions", "test", "success", 15368, 1, true, "/repos/o/r/actions/runs/7/attempts/1/jobs"},
		{"a status fails", "github-actions", "test", "failure", 15368, 1, false, ""},
		{"a status pending", "github-actions", "test", "pending", 15368, 1, false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := &cleanupHost{check: tc.check, slug: tc.slug, status: tc.status, app: tc.app, attempt: tc.attempt}
			srv := githubtest.NewServer(t, h)
			defer srv.Close()
			c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
			ci, err := c.CommitCI(context.Background(), "o", "r", "abc", "Mergepace merge rules", 42)
			if err != nil || ci.State != ChecksFailing {
				t.Fatalf("CommitCI = %+v, %v; want failing", ci, err)
			}
			runs, err := c.HeadRuns(context.Background(), "o", "r", "abc")
			if err != nil {
				t.Fatal(err)
			}
			h.reads, h.runsRead = 0, 0
			got, err := c.CleanupOnly(context.Background(), "o", "r", ci, runs)
			if err != nil || got != tc.want {
				t.Errorf("CleanupOnly = %v, %v; want %v", got, err, tc.want)
			}
			if h.jobsPath != tc.jobs {
				t.Errorf("read jobs at %q, want %q", h.jobsPath, tc.jobs)
			}
			// #1228: the checks and statuses come from CommitCI's reads;
			// #1296: the runs from HeadRuns' read.
			if h.reads != 0 || h.runsRead != 0 {
				t.Errorf("CleanupOnly read the checks or statuses %d times and the runs %d times, want none", h.reads, h.runsRead)
			}
		})
	}
}

// #1228: CommitCI says whether its checks and statuses leave a clean-up
// only failure possible (CI.ActionsOnly), so CleanupOnly reads them once.
// #1259: exactly 100 check runs fill one page; the empty second page
// CommitCI asks for doesn't make it "more than one page", so a clean-up
// only failure among them is still told. A second page with runs on it
// still does.
func TestCommitCIActionsOnly(t *testing.T) {
	const actionsFailed = `{"name":"test","status":"completed","conclusion":"failure","app":{"id":15368,"slug":"github-actions"}}`
	const lintPassed = `{"name":"lint","status":"completed","conclusion":"success","app":{"id":15368,"slug":"github-actions"}}`
	// passed gives n passing check runs named from lint-<from> on.
	passed := func(n, from int) []string {
		runs := make([]string, 0, n)
		for i := from; i < from+n; i++ {
			runs = append(runs, fmt.Sprintf(`{"name":"lint-%d","status":"completed","conclusion":"success","app":{"id":15368,"slug":"github-actions"}}`, i))
		}
		return runs
	}
	hundred := append([]string{actionsFailed}, passed(99, 1)...)
	cases := []struct {
		name   string
		first  []string // check runs on page 1
		second []string // check runs on page 2
		status string
		total  int
		want   bool
	}{
		{"actions failed", []string{actionsFailed, lintPassed}, nil, "", 2, true},
		{"other check cancelled", []string{actionsFailed, `{"name":"lint","status":"completed","conclusion":"cancelled","app":{"id":15368,"slug":"github-actions"}}`}, nil, "", 2, false},
		{"other check running", []string{actionsFailed, `{"name":"lint","status":"in_progress","app":{"id":15368,"slug":"github-actions"}}`}, nil, "", 2, false},
		{"other CI failed", []string{actionsFailed, `{"name":"ci","status":"completed","conclusion":"failure","app":{"id":9,"slug":"circleci"}}`}, nil, "", 2, false},
		{"more than one page", []string{actionsFailed, lintPassed}, nil, "", 101, false},
		{"100 runs, one page", hundred, nil, "", 100, true},
		{"101 runs, two pages", hundred, passed(1, 100), "", 101, false},
		{"status passes", []string{actionsFailed, lintPassed}, nil, "success", 2, true},
		{"status fails", []string{actionsFailed, lintPassed}, nil, "failure", 2, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/check-runs"):
					runs := tc.second
					if r.URL.Query().Get("page") == "1" {
						runs = tc.first
					}
					fmt.Fprintf(w, `{"total_count":%d,"check_runs":[%s]}`, tc.total, strings.Join(runs, ","))
				case strings.HasSuffix(r.URL.Path, "/status"):
					if tc.status == "" {
						fmt.Fprint(w, `{"state":"pending","total_count":0}`)
						return
					}
					fmt.Fprintf(w, `{"state":%q,"total_count":1}`, tc.status)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
			ci, err := c.CommitCI(context.Background(), "o", "r", "abc", "", 0)
			if err != nil || ci.State != ChecksFailing || ci.ActionsOnly != tc.want {
				t.Errorf("CommitCI = %+v, %v; want failing, ActionsOnly %v", ci, err, tc.want)
			}
		})
	}
}

// #1339: jobs no runner took (no runner name, no steps) are told apart
// from a failed test; anything else counts as a real failure.
func TestNoRunnerJobs(t *testing.T) {
	cases := []struct {
		name string
		jobs []cleanupJob
		want bool
	}{
		{"no runner, no steps", []cleanupJob{{Status: "completed", Conclusion: "failure"}}, true},
		{"passed job beside it", []cleanupJob{{Status: "completed", Conclusion: "success", RunnerName: "r"}, {Status: "completed", Conclusion: "failure"}}, true},
		{"runner named", []cleanupJob{{Status: "completed", Conclusion: "failure", RunnerName: "r1"}}, false},
		{"unfinished job", []cleanupJob{{Status: "queued"}}, false},
		{"cancelled job", []cleanupJob{{Status: "completed", Conclusion: "cancelled"}}, false},
		{"no failed job", []cleanupJob{{Status: "completed", Conclusion: "success"}}, false},
		{"no jobs", nil, false},
	}
	for _, tc := range cases {
		if got := noRunnerJobs(tc.jobs); got != tc.want {
			t.Errorf("%s: noRunnerJobs = %v, want %v", tc.name, got, tc.want)
		}
	}
	steps := []cleanupJob{{Status: "completed", Conclusion: "failure"}}
	steps[0].Steps = make([]struct {
		Name       string `json:"name"`
		Status     string `json:"status"`
		Conclusion string `json:"conclusion"`
	}, 1)
	if noRunnerJobs(steps) {
		t.Error("a job with a step counted as never run")
	}
}

// #1339: Client.NoRunner reads the failed run's jobs from fixtures.
func TestClientNoRunner(t *testing.T) {
	for _, tc := range []struct {
		name, jobs string
		want       bool
	}{
		{"no runner", `{"total_count":1,"jobs":[{"status":"completed","conclusion":"failure","runner_id":null,"runner_name":null,"steps":[]}]}`, true},
		{"ran tests", `{"total_count":1,"jobs":[{"status":"completed","conclusion":"failure","runner_name":"GitHub Actions 1","steps":[{"name":"Test","status":"completed","conclusion":"failure"}]}]}`, false},
		{"more jobs than read", `{"total_count":9,"jobs":[{"status":"completed","conclusion":"failure"}]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/check-runs"):
					fmt.Fprint(w, `{"total_count":1,"check_runs":[{"name":"test","status":"completed","conclusion":"failure","app":{"id":15368,"slug":"github-actions"}}]}`)
				case strings.HasSuffix(r.URL.Path, "/status"):
					fmt.Fprint(w, `{"state":"pending","total_count":0}`)
				case strings.HasSuffix(r.URL.Path, "/actions/runs"):
					fmt.Fprint(w, `{"total_count":1,"workflow_runs":[{"id":7,"status":"completed","conclusion":"failure","run_attempt":1}]}`)
				case strings.HasSuffix(r.URL.Path, "/jobs"):
					fmt.Fprint(w, tc.jobs)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
			ci, err := c.CommitCI(context.Background(), "o", "r", "abc", "", 0)
			if err != nil || ci.State != ChecksFailing {
				t.Fatalf("CommitCI = %+v, %v; want failing", ci, err)
			}
			runs, err := c.HeadRuns(context.Background(), "o", "r", "abc")
			if err != nil {
				t.Fatal(err)
			}
			got, err := c.NoRunner(context.Background(), "o", "r", ci, runs)
			if err != nil || got != tc.want {
				t.Errorf("NoRunner = %v, %v; want %v", got, err, tc.want)
			}
		})
	}
}

// requiredHost answers a branch's rules (rulePages full pages of 100
// rules, then rule's page) and its summary (branch, or 404 when empty), and
// counts rule pages read. Its protection settings are read by no code now
// (the summary has them, #2262): a read of them fails the test.
type requiredHost struct {
	t           *testing.T // set by client, or by the test serving it
	rulesStatus int        // when set, the rules read answers this status with rulesBody
	rulesBody   string
	rulePages   int
	rule        string
	branch      string
	pagesRead   int
}

func (h *requiredHost) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/repos/o/r/rules/branches/main":
		h.pagesRead++
		if h.rulesStatus != 0 {
			http.Error(w, h.rulesBody, h.rulesStatus)
			return
		}
		page := 0
		fmt.Sscanf(r.URL.Query().Get("page"), "%d", &page)
		if page <= h.rulePages {
			rules := make([]string, 100)
			for i := range rules {
				rules[i] = `{"type":"pull_request"}`
			}
			fmt.Fprint(w, "["+strings.Join(rules, ",")+"]")
			return
		}
		fmt.Fprint(w, "["+h.rule+"]")
	case r.URL.Path == "/repos/o/r/branches/main/protection/required_status_checks":
		h.t.Error("the branch's protection settings were read; no code reads them now")
		http.Error(w, "is never read", http.StatusInternalServerError)
	case r.URL.Path == "/repos/o/r/branches/main" && h.branch != "":
		fmt.Fprint(w, h.branch)
	case r.URL.Path == "/repos/o/r/pulls/3":
		fmt.Fprint(w, `{"number":3,"state":"open","base":{"ref":"main"},"head":{"sha":"abc"}}`)
	default:
		http.NotFound(w, r)
	}
}

func (h *requiredHost) client(t *testing.T) *Client {
	t.Helper()
	h.t = t
	srv := githubtest.NewServer(t, h)
	return &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
}

const (
	unprotectedMain = `{"name":"main","protected":false}`
	hiddenMain      = `{"name":"main","protected":true}`
)

func protectedMain(checks string) string {
	return `{"name":"main","protected":true,"protection":{"enabled":true,"required_status_checks":{"enforcement_level":"everyone",` + checks + `}}}`
}

// #1376, #2233: CheckRequired reads classic protection from the branch's
// protection summary, as requiredCheckApps does, never the protection
// settings (they need Administration; here a read of them fails the test). A
// protected branch whose protection isn't shown, or a branch it can't
// read, is an error (unread), never "not required".
func TestCheckRequiredForbiddenReadsSummary(t *testing.T) {
	for _, tc := range []struct {
		name, branch, want string
		unknown            bool
	}{
		{name: "unprotected", branch: unprotectedMain, want: NotRequired},
		{name: "required from the app", branch: protectedMain(`"contexts":["mergepace"],"checks":[{"context":"mergepace","app_id":42}]`), want: Required},
		{name: "required from another app", branch: protectedMain(`"contexts":["mergepace"],"checks":[{"context":"mergepace","app_id":7}]`), want: OtherApp},
		{name: "required by name", branch: protectedMain(`"contexts":["mergepace"],"checks":[]`), want: Unpinned},
		{name: "other checks", branch: protectedMain(`"contexts":["test"],"checks":[{"context":"test","app_id":15368}]`), want: NotRequired},
		{name: "enforcement off", branch: `{"name":"main","protected":true,"protection":{"required_status_checks":{"enforcement_level":"off","contexts":["mergepace"],"checks":[]}}}`, want: NotRequired},
		{name: "protection not shown", branch: hiddenMain, unknown: true},
		{name: "branch unreadable", unknown: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &requiredHost{rule: "", branch: tc.branch}
			got, err := h.client(t).CheckRequired(context.Background(), "o", "r", "main", "mergepace", 42)
			if tc.unknown {
				if err == nil {
					t.Fatalf("CheckRequired = %q, want an error", got)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("CheckRequired = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
	// A ruleset's requirement still counts when the summary shows none.
	h := &requiredHost{rule: `{"type":"required_status_checks","parameters":{"required_status_checks":[{"context":"mergepace","integration_id":42}]}}`,
		branch: unprotectedMain}
	if got, err := h.client(t).CheckRequired(context.Background(), "o", "r", "main", "mergepace", 42); err != nil || got != Required {
		t.Fatalf("ruleset: %q, %v; want %q", got, err, Required)
	}
	// An unprotected branch: what the rulesets say.
	h = &requiredHost{branch: unprotectedMain}
	if got, err := h.client(t).CheckRequired(context.Background(), "o", "r", "main", "mergepace", 42); err != nil || got != NotRequired {
		t.Fatalf("not protected: %q, %v; want %q", got, err, NotRequired)
	}
}

// #1381: CheckRequired reads at most requiredRulePages pages of rules, like
// requiredChecks; when the last one read is full, the check may be required
// by a rule not read, so it can't tell (errRequiredUnknown), never "not
// required".
func TestCheckRequiredRulePages(t *testing.T) {
	const rule = `{"type":"required_status_checks","parameters":{"required_status_checks":[{"context":"mergepace","integration_id":42}]}}`
	h := &requiredHost{rulePages: requiredRulePages - 1, rule: rule}
	if got, err := h.client(t).CheckRequired(context.Background(), "o", "r", "main", "mergepace", 42); err != nil || got != Required {
		t.Fatalf("rule on the last page read: %q, %v; want %q", got, err, Required)
	}
	if h.pagesRead != requiredRulePages {
		t.Errorf("read %d pages of rules, want %d", h.pagesRead, requiredRulePages)
	}
	for _, extra := range []int{0, 3} {
		h = &requiredHost{rulePages: requiredRulePages + extra, rule: rule}
		got, err := h.client(t).CheckRequired(context.Background(), "o", "r", "main", "mergepace", 42)
		if !errors.Is(err, errRequiredUnknown) {
			t.Fatalf("%d full pages: CheckRequired = %q, %v; want errRequiredUnknown", requiredRulePages+extra, got, err)
		}
		if h.pagesRead != requiredRulePages {
			t.Errorf("%d full pages: read %d pages of rules, want %d", requiredRulePages+extra, h.pagesRead, requiredRulePages)
		}
	}
}

// requiredChecks reads the rules page by page and the branch's summary; it
// can't tell (errRequiredUnknown) when the rules go past
// requiredRulePages full pages or the protection isn't shown.
func TestRequiredChecks(t *testing.T) {
	const rule = `{"type":"required_status_checks","parameters":{"required_status_checks":[{"context":"preview"}]}}`
	for _, tc := range []struct {
		name      string
		h         requiredHost
		want      []string
		unknown   bool
		pagesRead int
	}{
		{name: "rules", h: requiredHost{rule: rule, branch: unprotectedMain}, want: []string{"preview"}, pagesRead: 1},
		{name: "rules on the last page read", h: requiredHost{rulePages: requiredRulePages - 1, rule: rule, branch: unprotectedMain}, want: []string{"preview"}, pagesRead: requiredRulePages},
		{name: "more rules than read", h: requiredHost{rulePages: requiredRulePages, rule: rule, branch: unprotectedMain}, unknown: true, pagesRead: requiredRulePages},
		{name: "branch protection", h: requiredHost{branch: protectedMain(`"contexts":["lint"],"checks":[{"context":"test","app_id":15368}]`)}, want: []string{"lint", "test"}, pagesRead: 1},
		{name: "protection not shown", h: requiredHost{branch: hiddenMain}, unknown: true, pagesRead: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := tc.h
			got, err := h.client(t).requiredChecks(context.Background(), "o", "r", "main")
			if h.pagesRead != tc.pagesRead {
				t.Errorf("read %d pages of rules, want %d", h.pagesRead, tc.pagesRead)
			}
			if tc.unknown {
				if !errors.Is(err, errRequiredUnknown) {
					t.Fatalf("requiredChecks = %v, %v; want errRequiredUnknown", got, err)
				}
				return
			}
			if err != nil || len(got) != len(tc.want) {
				t.Fatalf("requiredChecks = %v, %v; want %v", got, err, tc.want)
			}
			for _, w := range tc.want {
				if !got[w] {
					t.Fatalf("requiredChecks = %v; want %v", got, tc.want)
				}
			}
		})
	}
}

// OtherAppsOnly names the other apps when only their checks failed and
// none is required; anything else (or what it can't read) is a failure to
// fix ("").
func TestOtherAppsOnly(t *testing.T) {
	preview := FailedCheck{Name: "preview", App: "cloudflare-workers-and-pages", AppName: "Cloudflare Pages"}
	docs := FailedCheck{Name: "docs", App: "netlify", AppName: "Netlify"}
	tests := FailedCheck{Name: "test", App: actionsSlug, AppName: "GitHub Actions"}
	failing := func(f ...FailedCheck) CI { return CI{State: ChecksFailing, Failed: f} }
	const ruleFor = `{"type":"required_status_checks","parameters":{"required_status_checks":[{"context":"preview"}]}}`
	for _, tc := range []struct {
		name string
		ci   CI
		h    requiredHost
		want string
	}{
		{name: "preview only", ci: failing(preview), h: requiredHost{branch: unprotectedMain}, want: "Cloudflare Pages"},
		{name: "two apps", ci: failing(preview, docs), h: requiredHost{branch: unprotectedMain}, want: "Cloudflare Pages, Netlify"},
		{name: "Actions too", ci: failing(preview, tests), h: requiredHost{branch: unprotectedMain}},
		{name: "app not named", ci: failing(FailedCheck{Name: "lint"}), h: requiredHost{branch: unprotectedMain}},
		{name: "a status failed", ci: CI{State: ChecksFailing, Failed: []FailedCheck{preview}, StatusFailed: true}, h: requiredHost{branch: unprotectedMain}},
		{name: "more failed than kept", ci: CI{State: ChecksFailing, Failed: []FailedCheck{preview}, FailedMore: true}, h: requiredHost{branch: unprotectedMain}},
		{name: "not failing", ci: CI{State: ChecksPassing}, h: requiredHost{branch: unprotectedMain}},
		{name: "required by a rule", ci: failing(preview), h: requiredHost{rule: ruleFor, branch: unprotectedMain}},
		{name: "required by protection", ci: failing(preview), h: requiredHost{branch: protectedMain(`"contexts":["preview"],"checks":[]`)}},
		{name: "rules past the pages read", ci: failing(preview), h: requiredHost{rulePages: requiredRulePages, branch: unprotectedMain}},
		{name: "protection not shown", ci: failing(preview), h: requiredHost{branch: hiddenMain}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := tc.h
			got, err := h.client(t).OtherAppsOnly(context.Background(), "o", "r", 3, tc.ci)
			if err != nil || got != tc.want {
				t.Fatalf("OtherAppsOnly = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

// #1869: a plan without rulesets ("Upgrade to GitHub Pro…" on the rules
// read) counts as no rulesets, and branch protection is still read; any
// other refusal of the rules read still can't tell, so the failure counts
// as one to fix.
func TestOtherAppsOnlyPlanWithoutRulesets(t *testing.T) {
	t.Parallel()
	preview := FailedCheck{Name: "preview", App: "cloudflare-workers-and-pages", AppName: "Cloudflare Pages"}
	ci := CI{State: ChecksFailing, Failed: []FailedCheck{preview}}
	const plan = `{"message":"Upgrade to GitHub Pro or make this repository public to enable this feature.","status":"403"}`
	for _, tc := range []struct {
		name    string
		h       requiredHost
		want    string
		wantErr bool
	}{
		{name: "not protected", h: requiredHost{rulesStatus: http.StatusForbidden, rulesBody: plan, branch: unprotectedMain}, want: "Cloudflare Pages"},
		{name: "protection requires others", h: requiredHost{rulesStatus: http.StatusForbidden, rulesBody: plan, branch: protectedMain(`"contexts":["test"],"checks":[]`)}, want: "Cloudflare Pages"},
		{name: "required by protection", h: requiredHost{rulesStatus: http.StatusForbidden, rulesBody: plan, branch: protectedMain(`"contexts":["preview"],"checks":[]`)}},
		{name: "protection not shown", h: requiredHost{rulesStatus: http.StatusForbidden, rulesBody: plan, branch: hiddenMain}},
		{name: "other 403", h: requiredHost{rulesStatus: http.StatusForbidden, rulesBody: `{"message":"Resource not accessible by integration"}`, branch: unprotectedMain}, wantErr: true},
		{name: "500", h: requiredHost{rulesStatus: http.StatusInternalServerError, rulesBody: `{"message":"Server Error"}`, branch: unprotectedMain}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := tc.h
			got, err := h.client(t).OtherAppsOnly(context.Background(), "o", "r", 3, ci)
			if got != tc.want || (err != nil) != tc.wantErr {
				t.Fatalf("OtherAppsOnly = %q, %v; want %q (error %v)", got, err, tc.want, tc.wantErr)
			}
		})
	}
}

// pendingHost is requiredHost with the head's check runs and combined
// status, for OtherAppsPending.
type pendingHost struct {
	requiredHost
	runs, status string
}

func (h *pendingHost) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/repos/o/r/commits/abc/check-runs":
		fmt.Fprint(w, h.runs)
	case "/repos/o/r/commits/abc/status":
		fmt.Fprint(w, or(h.status, `{"state":"pending","total_count":0}`))
	default:
		h.requiredHost.ServeHTTP(w, r)
	}
}

func or(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// #1733: a check from another app still running after the repository's
// own CI finished is named, with when the own CI finished; anything else
// (own CI still running, an app not named, a pending status, a required
// check, more runs than read) gives "".
func TestOtherAppsPending(t *testing.T) {
	t.Parallel()

	const (
		done    = `{"name":"test","status":"completed","conclusion":"success","completed_at":"2026-11-13T00:29:00Z","app":{"id":15368,"slug":"github-actions","name":"GitHub Actions"}}`
		lint    = `{"name":"lint","status":"completed","conclusion":"success","completed_at":"2026-11-13T00:27:00Z","app":{"id":15368,"slug":"github-actions","name":"GitHub Actions"}}`
		running = `{"name":"test","status":"in_progress","app":{"id":15368,"slug":"github-actions","name":"GitHub Actions"}}`
		preview = `{"name":"preview","status":"in_progress","app":{"id":7,"slug":"cloudflare-workers-and-pages","name":"Cloudflare Pages"}}`
		netlify = `{"name":"docs","status":"queued","app":{"id":8,"slug":"netlify","name":"Netlify"}}`
		unnamed = `{"name":"lint2","status":"in_progress","app":{}}`
		ours    = `{"name":"Mergepace merge rules","status":"in_progress","app":{"id":99,"slug":"mergepace","name":"Mergepace"}}`
		rule    = `{"type":"required_status_checks","parameters":{"required_status_checks":[{"context":"preview"}]}}`
	)
	runs := func(r ...string) string {
		return fmt.Sprintf(`{"total_count":%d,"check_runs":[%s]}`, len(r), strings.Join(r, ","))
	}
	finished, _ := time.Parse(time.RFC3339, "2026-11-13T00:29:00Z")
	for _, tc := range []struct {
		name string
		h    pendingHost
		want string
	}{
		{name: "preview running", h: pendingHost{runs: runs(lint, done, preview, ours)}, want: "Cloudflare Pages"},
		{name: "two apps", h: pendingHost{runs: runs(done, netlify, preview)}, want: "Cloudflare Pages, Netlify"},
		{name: "a passing status", h: pendingHost{runs: runs(done, preview), status: `{"state":"success","total_count":1}`}, want: "Cloudflare Pages"},
		{name: "own CI running", h: pendingHost{runs: runs(running, preview)}},
		{name: "no own CI", h: pendingHost{runs: runs(preview)}},
		{name: "nothing running", h: pendingHost{runs: runs(done)}},
		{name: "app not named", h: pendingHost{runs: runs(done, unnamed)}},
		{name: "a pending status", h: pendingHost{runs: runs(done, preview), status: `{"state":"pending","total_count":1}`}},
		{name: "more runs than read", h: pendingHost{runs: `{"total_count":101,"check_runs":[` + done + `,` + preview + `]}`}},
		{name: "required by a rule", h: pendingHost{runs: runs(done, preview), requiredHost: requiredHost{rule: rule}}},
		{name: "protection not shown", h: pendingHost{runs: runs(done, preview), requiredHost: requiredHost{branch: hiddenMain}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h := tc.h
			if h.branch == "" {
				h.branch = unprotectedMain
			}
			h.t = t
			srv := githubtest.NewServer(t, &h)
			c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
			got, since, err := c.OtherAppsPending(context.Background(), "o", "r", 3, "abc", "Mergepace merge rules", 99)
			if err != nil || got != tc.want {
				t.Fatalf("OtherAppsPending = %q, %v; want %q", got, err, tc.want)
			}
			if tc.want != "" && !since.Equal(finished) {
				t.Fatalf("since %v, want %v (the last own check run's end)", since, finished)
			}
		})
	}
}
