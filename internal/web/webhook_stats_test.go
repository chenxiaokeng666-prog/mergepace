package web

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

// A pull request's size is recorded on open, push and merge from its own
// payload; a payload without the numbers records nothing.
func TestWebhookRecordsPRSize(t *testing.T) {
	t.Parallel()

	app, srv := boardServer(t)
	closed := stamp(time.Now())
	pr := func(action, nums string) string {
		return `{"action":"` + action + `","repository":{"full_name":"acme/app","default_branch":"main"},` +
			`"pull_request":{"number":7,"state":"open","merged":` + fmt.Sprint(action == "closed") + `,"closed_at":"` + closed + `","user":{"login":"octo"},` +
			`"head":{"ref":"claude/x","sha":"ffffffffffffffff"}` + nums + `}}`
	}
	nums := func(a, d, f, c int) string {
		return fmt.Sprintf(`,"additions":%d,"deletions":%d,"changed_files":%d,"commits":%d`, a, d, f, c)
	}
	for _, body := range []string{
		pr("opened", nums(120, 30, 4, 2)),
		pr("synchronize", nums(130, 31, 5, 3)),
		pr("closed", nums(140, 32, 6, 4)),
		// Redeliveries add nothing; a push with a new head SHA and the
		// same numbers is a new push and is recorded.
		pr("opened", nums(120, 30, 4, 2)),
		pr("synchronize", nums(130, 31, 5, 3)),
		pr("closed", nums(140, 32, 6, 4)),
		strings.Replace(pr("synchronize", nums(130, 31, 5, 3)), "ffffffffffffffff", "eeeeeeeeeeeeeeee", 1),
		pr("opened", ``),
		pr("synchronize", `,"additions":5`),
	} {
		// The closed delivery sent again is answered "Already handled."
		if code := deliver(t, srv.URL, "pull_request", body, sign("s3cret", body)); code != http.StatusNoContent && code != http.StatusOK {
			t.Fatalf("delivery: %d", code)
		}
	}
	got := statsEvents(app, events.PRSize)
	want := []string{"+120 -30 files 4 commits 2", "+130 -31 files 5 commits 3", "+140 -32 files 6 commits 4", "+130 -31 files 5 commits 3"}
	if len(got) != len(want) {
		t.Fatalf("%d pr_size events, want %d: %+v", len(got), len(want), got)
	}
	for i, w := range want {
		if got[i].PR != 7 || got[i].Detail != w {
			t.Errorf("event %d: %+v, want %q", i, got[i], w)
		}
	}
}

// Every finished test run is recorded with its conclusion and minutes, on
// pull requests and on pushes to the default branch; runs on other branches
// without a pull request, and fork pull requests from a branch named like
// the default branch, are not.
func TestWebhookRecordsTestRuns(t *testing.T) {
	t.Parallel()

	app, srv := boardServer(t)
	runFrom := func(conclusion, branch, prs, event, headRepo string) string {
		return `{"action":"completed","repository":{"full_name":"acme/app","default_branch":"main"},` +
			`"workflow_run":{"id":9,"name":"go test","head_sha":"abc","head_branch":"` + branch + `","event":"` + event + `",` +
			`"head_repository":{"full_name":"` + headRepo + `"},` +
			`"conclusion":"` + conclusion + `","run_started_at":"2026-11-01T10:00:00Z","updated_at":"2026-11-01T10:04:59Z",` +
			`"pull_requests":[` + prs + `]}}`
	}
	run := func(conclusion, branch, prs string) string {
		return runFrom(conclusion, branch, prs, "push", "acme/app")
	}
	for _, body := range []string{
		run("cancelled", "claude/x", `{"number":3}`),
		run("success", "main", ``),
		run("skipped", "claude/x", `{"number":4}`),
		run("failure", "other", ``),
		run("", "main", ``),
		// A fork's pull request from the fork's own main lists no pull
		// requests: it is no default-branch run.
		runFrom("failure", "main", ``, "pull_request", "outsider/app"),
		runFrom("failure", "main", ``, "pull_request_target", "acme/app"),
		runFrom("failure", "main", ``, "push", "outsider/app"),
	} {
		if code := deliver(t, srv.URL, "workflow_run", body, sign("s3cret", body)); code != http.StatusNoContent {
			t.Fatalf("delivery: %d", code)
		}
	}
	got := statsEvents(app, events.TestRun)
	want := []struct {
		pr     int
		detail string
	}{{3, "go test cancelled 4"}, {0, "go test success 4 main"}, {4, "go test skipped 4"}}
	if len(got) != len(want) {
		t.Fatalf("%d test_run events, want %d: %+v", len(got), len(want), got)
	}
	for i, w := range want {
		if got[i].PR != w.pr || got[i].Detail != w.detail {
			t.Errorf("event %d: %+v, want PR %d %q", i, got[i], w.pr, w.detail)
		}
	}
	if len(kindEvents(app, events.TestRun)) != 0 {
		t.Error("test_run shown among the newest events")
	}
}

// A redelivered workflow_run records its test run once; a run listing
// another repository's pull request records nothing for it; a long name
// keeps the whole Detail.
func TestWebhookTestRunRedeliveryForeignPRAndLongName(t *testing.T) {
	t.Parallel()

	app, srv := boardServer(t)
	name := strings.Repeat("n", 400)
	body := `{"action":"completed","repository":{"full_name":"acme/app","default_branch":"main"},` +
		`"workflow_run":{"id":77,"run_attempt":1,"name":"` + name + `","conclusion":"success",` +
		`"run_started_at":"2026-11-01T10:00:00Z","updated_at":"2026-11-01T10:03:00Z",` +
		`"pull_requests":[` +
		`{"url":"https://api.github.com/repos/acme/app/pulls/3","id":103,"number":3,` +
		`"head":{"ref":"feat","sha":"abc","repo":{"id":1,"url":"https://api.github.com/repos/acme/app","name":"app"}},` +
		`"base":{"ref":"main","sha":"def","repo":{"id":1,"url":"https://api.github.com/repos/acme/app","name":"app"}}},` +
		`{"url":"https://api.github.com/repos/other/app/pulls/5","id":105,"number":5,` +
		`"head":{"ref":"feat","sha":"abc","repo":{"id":2,"url":"https://api.github.com/repos/other/app","name":"app"}},` +
		`"base":{"ref":"main","sha":"def","repo":{"id":2,"url":"https://api.github.com/repos/other/app","name":"app"}}}]}}`
	for i := 0; i < 2; i++ {
		if code := deliver(t, srv.URL, "workflow_run", body, sign("s3cret", body)); code != http.StatusNoContent {
			t.Fatalf("delivery: %d", code)
		}
	}
	got := statsEvents(app, events.TestRun)
	if len(got) != 1 || got[0].PR != 3 {
		t.Fatalf("test_run events %+v, want one on PR 3", got)
	}
	if want := strings.Repeat("n", 150) + " success 3"; got[0].Detail != want {
		t.Errorf("Detail %q, want %q", got[0].Detail, want)
	}
	if len(kindEvents(app, events.CIPassed)) == 0 {
		t.Error("no ci_passed event: PR 3 must get one")
	}
	for _, e := range kindEvents(app, events.CIPassed) {
		if e.PR != 3 {
			t.Errorf("ci_passed on PR %d: another repository's pull request must be skipped", e.PR)
		}
	}
}
