package web

import (
	"net/http"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
	"github.com/mergepace/mergepace/internal/config"
)

// ownerLimitHost is a fake GitHub for acme/app at the open pull request
// limit (3 open, Most agents at once 1): #21's own pull request (#100, on
// claude/21-fix, opened by octo and closing #21) holds docs/fix.md, and two
// more fill the limit. None is merged.
func ownerLimitHost() http.Handler {
	pull := func(n, branch, author, body string) string {
		return `{"number":` + n + `,"body":"` + body + `","head":{"ref":"` + branch + `","repo":{"full_name":"acme/app"}},"base":{"ref":"main","repo":{"full_name":"acme/app"}},"user":{"login":"` + author + `"}}`
	}
	return githubtest.Routes{
		"/repos/acme/app":           `{"default_branch":"main"}`,
		"/repos/acme/app/issues":    `[{"number":20,"title":"New work","body":"Paths: docs/new.md","author_association":"MEMBER"},{"number":21,"title":"Has a pull request","body":"Paths: docs/fix.md","author_association":"MEMBER"}]`,
		"/repos/acme/app/issues/20": `{"number":20,"state":"open"}`,
		"/repos/acme/app/issues/21": `{"number":21,"state":"open"}`,
		"/repos/acme/app/pulls": `[` + pull("100", "claude/21-fix", "octo", "Closes #21") + `,` +
			pull("101", "claude/31-x", "claude[bot]", "") + `,` + pull("102", "claude/32-y", "claude[bot]", "") + `]`,
		"/repos/acme/app/pulls/100/files": `[{"filename":"docs/fix.md"}]`,
		"/repos/acme/app/pulls/101/files": `[{"filename":"other/1.go"}]`,
		"/repos/acme/app/pulls/102/files": `[{"filename":"other/2.go"}]`,
		"/repos/acme/app/actions/runs":    `{"total_count":0,"workflow_runs":[]}`,
	}
}

// #6590: a start key's agent name carries no login, so the claim API tells
// the router whose key asks (the maker of the worker key it came from).
// With a start key from octo's worker key, the fix for octo's open pull
// request is granted at the open pull request limit, by its issue and by
// its branch, while new work still waits. With a key that has no maker, a
// start key from kate's worker key, or an Agents-tab key whose agent name
// leaves out its login, the pull request isn't the claimer's and its files
// stay held.
func TestAPIClaimFixWithStartKeyOfThePullsAuthor(t *testing.T) {
	t.Parallel()
	gh := githubtest.NewServer(t, ownerLimitHost())
	t.Cleanup(gh.Close)
	w := newWebTest(t, withGitHub(gh), withTokens(), withConfig(func(c *config.Config) {
		c.Pace.MinAgents, c.Pace.MaxAgents = 1, 1 // limit 3
	}))
	app, now := w.App, time.Now()
	worker := func(by string, id int64) agenttoken.Claims {
		_, c, err := app.Tokens.MakeWorker([]string{"acme/app"}, agenttoken.RoleBuilder, by, id, now)
		if err != nil {
			t.Fatal(err)
		}
		app.Issued.Add(c, now)
		return c
	}
	startKey := func(w agenttoken.Claims, id string) string {
		tok, c, err := app.Tokens.MakeStart(w, "acme/app", id, now)
		if err != nil {
			t.Fatal(err)
		}
		app.Issued.Add(c, now)
		return tok
	}
	octo, kate := worker("octo", 1), worker("kate", 2)
	octoStart, kateStart := startKey(octo, "s-00000000c1"), startKey(kate, "s-00000000c3")
	noMaker, _, _ := listed(t, app)(app.Tokens.Make("acme/app", "", now))
	octoKey, _, _ := listed(t, app)(app.Tokens.Make("acme/app", "octo", now))

	claim := func(key, agent, task, path string) (int, map[string]any) {
		t.Helper()
		return post(t, w.Srv.URL+"/api/v1/claim", key, `{"repo":"acme/app","agent":"`+agent+`","task":"`+task+`","paths":["`+path+`"]}`)
	}
	release := func(out map[string]any) {
		t.Helper()
		id, _ := out["lease"].(map[string]any)["id"].(string)
		if err := app.Router.Leases.Release(id); err != nil {
			t.Fatal(err)
		}
	}

	// Not the claimer's pull request: its files stay held.
	for _, c := range []struct{ name, key, agent string }{
		{"a key with no maker", noMaker, "worker-box-s-00000000c2"},
		{"a start key from a worker key kate made", kateStart, "worker-box-s-00000000c3"},
		{"an Agents-tab key without its login in the name", octoKey, "b1"},
	} {
		if code, out := claim(c.key, c.agent, "#21", "docs/fix.md"); out["status"] == "assigned" {
			t.Fatalf("%s: %d %v, want the fix refused", c.name, code, out)
		}
	}
	// A start key from the worker key octo made, by the issue and by the
	// branch: the fix is granted at the limit.
	for _, c := range []struct{ name, key, agent, task string }{
		{"by the issue", octoStart, "worker-box-s-00000000c1", "#21"},
		{"by the branch", octoStart, "worker-box-s-00000000c1", "claude/21-fix"},
	} {
		code, out := claim(c.key, c.agent, c.task, "docs/fix.md")
		if code != http.StatusOK || out["status"] != "assigned" {
			t.Fatalf("%s: %d %v, want the fix granted", c.name, code, out)
		}
		release(out)
	}
	// New work still waits for the limit, whoever's key asks.
	if _, out := claim(octoStart, "worker-box-s-00000000c1", "#20", "docs/new.md"); out["status"] != "wait" {
		t.Fatalf("new work with octo's start key: %v, want a wait", out)
	}
}
