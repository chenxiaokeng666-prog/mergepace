package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agentrules"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/mcp"
	"github.com/mergepace/mergepace/internal/oauth"
	"github.com/mergepace/mergepace/internal/prompts"
	"github.com/mergepace/mergepace/internal/settings"
)

// ruleTitles lists an answer's rules as "<level>: <title>", and checks
// its note and version.
func ruleTitles(t *testing.T, out map[string]any) ([]string, string) {
	t.Helper()
	if out["rules_note"] != agentrules.Note {
		t.Fatalf("rules_note = %v, want the note", out["rules_note"])
	}
	v, _ := out["rules_version"].(string)
	if v == "" {
		t.Fatalf("no rules_version in %v", out)
	}
	list, _ := out["rules"].([]any)
	var got []string
	for _, x := range list {
		r := x.(map[string]any)
		from := r["from"].(map[string]any)
		got = append(got, from["level"].(string)+": "+r["title"].(string))
		if r["text"] == "" || from["label"] == "" {
			t.Fatalf("rule without text or label: %v", r)
		}
	}
	return got, v
}

func starterTitles() []string {
	var out []string
	for _, b := range agentrules.Starter() {
		out = append(out, "server: "+b.Title)
	}
	return out
}

// next and claim (API) carry the rules in force: the server's starter
// rules first, then the repository's own; its version changes with them.
func TestAPIAnswersCarryRules(t *testing.T) {
	t.Parallel()
	srv, app, done := countingAPIServer(t, "secret", nil)
	defer done()
	app.Settings = &settings.Store{Base: app.Router.Config}
	setModeForTest(t, app, "acme/app", settings.ModeFull) // not a new repository: it starts in Watch only (#1612)

	_, out := post(t, srv.URL+"/api/v1/next", "secret", `{"repo":"acme/app","agent":"b1"}`)
	if out["status"] != "assigned" {
		t.Fatalf("next: %v", out)
	}
	got, v1 := ruleTitles(t, out)
	if !reflect.DeepEqual(got, starterTitles()) {
		t.Fatalf("rules = %v, want the starter rules", got)
	}
	first := out["rules"].([]any)[0].(map[string]any)["from"].(map[string]any)
	if first["label"] != agentrules.StarterLabel {
		t.Fatalf("starter label = %v", first["label"])
	}

	if _, _, err := app.Settings.Update("acme/app", func(st *settings.Settings) {
		st.AgentRules = []agentrules.Block{{Title: "No vendor names outside adapters", Text: "Name no vendor outside internal/integration adapters."}}
	}); err != nil {
		t.Fatal(err)
	}
	_, out = post(t, srv.URL+"/api/v1/claim", "secret", `{"repo":"acme/app","agent":"b2","task":"fix-css","paths":["lib/app.go"]}`)
	if out["status"] != "assigned" {
		t.Fatalf("claim: %v", out)
	}
	got, v2 := ruleTitles(t, out)
	if want := append(starterTitles(), "repository: No vendor names outside adapters"); !reflect.DeepEqual(got, want) {
		t.Fatalf("rules = %v, want %v", got, want)
	}
	if v2 == v1 {
		t.Fatal("rules_version didn't change with the rules")
	}

	// An answer that hands nothing out carries none.
	_, out = post(t, srv.URL+"/api/v1/claim", "secret", `{"repo":"acme/app","agent":"b3","task":"other","paths":["lib/app.go"]}`)
	if out["status"] != "conflict" || out["rules"] != nil {
		t.Fatalf("conflict: %v", out)
	}
}

// agent_rules: [] turns the starter rules off: with no rules anywhere, an
// answer carries none.
func TestNoRulesNoField(t *testing.T) {
	t.Parallel()
	srv, app, done := countingAPIServer(t, "secret", nil)
	defer done()
	app.Router.Config.AgentRules = []agentrules.Block{}
	_, out := post(t, srv.URL+"/api/v1/next", "secret", `{"repo":"acme/app","agent":"b1"}`)
	if out["status"] != "assigned" || out["rules"] != nil || out["rules_version"] != nil {
		t.Fatalf("no rules: %v", out)
	}
}

// can-merge and approve (API) carry the same rules and version, for a
// reviewer to check the pull request against.
func TestMergeAnswersCarryRules(t *testing.T) {
	t.Parallel()
	srv, app, _ := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	if _, _, err := app.Settings.Update("acme/app", func(st *settings.Settings) {
		st.AgentRules = []agentrules.Block{{Title: "Tests first", Text: "Every change ships with its tests."}}
	}); err != nil {
		t.Fatal(err)
	}
	want := append(starterTitles(), "repository: Tests first")
	_, out := canMerge(t, srv.URL, 42)
	got, v := ruleTitles(t, out)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("can-merge rules = %v, want %v", got, want)
	}
	code, out := post(t, srv.URL+"/api/v1/approve", "tok", `{"repo":"acme/app","pr":42,"agent":"reviewer","head":"abc123"}`)
	if code != http.StatusOK || out["status"] != "approved" {
		t.Fatalf("approve: %d %v", code, out)
	}
	got, av := ruleTitles(t, out)
	if !reflect.DeepEqual(got, want) || av != v {
		t.Fatalf("approve rules = %v (%s), want %v (%s)", got, av, want, v)
	}
	// The approval records the version Mergepace computed, and a later
	// change to the rules doesn't undo it.
	if rec := app.Approvals.For("acme/app", 42, "abc123"); len(rec) != 1 || rec[0].RulesVersion != v {
		t.Fatalf("recorded approval = %+v, want rules version %q", rec, v)
	}
	if _, _, err := app.Settings.Update("acme/app", func(st *settings.Settings) { st.AgentRules = nil }); err != nil {
		t.Fatal(err)
	}
	if rec := app.Approvals.For("acme/app", 42, "abc123"); len(rec) != 1 || rec[0].RulesVersion != v {
		t.Fatalf("approval changed with the rules: %+v", rec)
	}
}

// The connector's next_task carries the rules too, and the server's
// instructions say to read them.
func TestConnectorAnswersCarryRules(t *testing.T) {
	t.Parallel()
	_, app := connectorApp(t, "write")
	octo := context.WithValue(context.Background(), mcpUserKey{}, &oauth.User{Login: "octo", ID: 1})
	var tool mcp.Tool
	for _, tl := range app.mcpTools(httptest.NewRequest("POST", "/mcp", nil)) {
		if tl.Name == "next_task" {
			tool = tl
		}
	}
	res, err := tool.Call(octo, json.RawMessage(`{"repo":"acme/app","agent":"b1"}`))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res)
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if out["status"] != "assigned" {
		t.Fatalf("next_task: %v", out)
	}
	if got, _ := ruleTitles(t, out); !reflect.DeepEqual(got, starterTitles()) {
		t.Fatalf("rules = %v", got)
	}
	if !strings.Contains(mcpRulesLine, "before you approve") {
		t.Fatalf("instructions line: %q", mcpRulesLine)
	}
}

// When a repository's settings can't be read just now, the rules carry only
// the server's, and the note says to ask again; nothing is dropped silently.
func TestRulesWhenSettingsCantBeRead(t *testing.T) {
	t.Parallel()
	_, app, _ := mergeSite(t)
	if _, _, err := app.Settings.Update("acme/app", func(st *settings.Settings) {
		st.AgentRules = []agentrules.Block{{Title: "Tests first", Text: "Every change ships with its tests."}}
	}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if rp := app.rulesFor(ctx, "acme/app"); len(rp.Rules) != len(agentrules.Starter())+1 || rp.RulesNote != agentrules.Note {
		t.Fatalf("readable: %+v", rp)
	}
	app.RepoIDs = &github.RepoIDs{Fetch: func(context.Context, string, string) (string, error) { return "", errors.New("down") }}
	rp := app.rulesFor(ctx, "acme/app")
	var got []string
	for _, r := range rp.Rules {
		got = append(got, r.From.Level+": "+r.Title)
	}
	if !reflect.DeepEqual(got, starterTitles()) {
		t.Fatalf("rules = %v, want only the server's", got)
	}
	if rp.RulesNote != agentrules.Note+" "+agentRulesUnread {
		t.Fatalf("rules_note = %q", rp.RulesNote)
	}
	if want := agentrules.Version(agentrules.Stack(agentrules.Server(agentrules.Starter())), nil); rp.RulesVersion != want {
		t.Fatalf("rules_version = %q, want the hash of the rules sent (%q)", rp.RulesVersion, want)
	}
}

// #2599: the version recorded on an approval and the one its answer carries
// come from one read of the rules, even if they change in between.
func TestApproveAnswerKeepsRecordedRulesVersion(t *testing.T) {
	t.Parallel()
	_, app, _ := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.Settings = &settings.Store{Base: app.Router.Config}
	ctx := connectorCtx("octo", 1)

	a, rules, err := app.approveBoundRules(ctx, "acme/app", 42, "octo/reviewer-s-1111", "abc123", connectorBinding(ctx))
	if err != nil {
		t.Fatal(err)
	}
	if a.RulesVersion == "" || a.RulesVersion != rules.RulesVersion {
		t.Fatalf("recorded %q, read %q", a.RulesVersion, rules.RulesVersion)
	}
	// The rules change after the approval was recorded.
	if _, _, err := app.Settings.Update("acme/app", func(st *settings.Settings) {
		st.AgentRules = []agentrules.Block{{Title: "New rule", Text: "Added later."}}
	}); err != nil {
		t.Fatal(err)
	}
	out := app.approveAnswerRules(ctx, a, rules, "")
	if out["rules_version"] != a.RulesVersion {
		t.Fatalf("answered %v, recorded %q", out["rules_version"], a.RulesVersion)
	}
}

// #2599: two spellings of one repository give one rules_version.
func TestRulesVersionIgnoresRepoSpelling(t *testing.T) {
	t.Parallel()
	_, app, _ := mergeSite(t)
	app.Settings = &settings.Store{Base: app.Router.Config}
	if _, _, err := app.Settings.Update("acme/app", func(st *settings.Settings) {
		st.AgentRules = []agentrules.Block{{Title: "Own rule", Text: "The repository's own."}}
	}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	lower := app.rulesFor(ctx, "acme/app")
	if lower.RulesVersion == "" {
		t.Fatal("no rules version")
	}
	if got := app.rulesFor(ctx, "Acme/App"); got.RulesVersion != lower.RulesVersion {
		t.Fatalf("Acme/App = %q, acme/app = %q", got.RulesVersion, lower.RulesVersion)
	}
}

// Blocks can name roles: a start's role_text ends with the blocks for its
// role (the server's, then the repository's), task answers carry only those
// for builders and reviewers, and editing a block changes the version.
func TestRoleBlocksInStartInfoAndAnswers(t *testing.T) {
	t.Parallel()
	_, app, db, _ := startInfoApp(t)
	now := time.Now()
	db.starts = append(db.starts,
		launcher.Start{ID: "s-00000000a7", Repo: "acme/app", Role: launcher.RolePlanner, Rule: "question", Task: "#7", At: now.Add(-time.Minute), Result: launcher.ResultPending})
	app.Launch.Store = db
	cfg := app.Router.Config
	cfg.AgentRules = []agentrules.Block{
		{Title: "Server for all", Text: "S-all."},
		{Title: "Server planners", Text: "S-plan.", Roles: []string{"planner"}},
	}
	app.Settings = &settings.Store{Base: cfg}
	repoBlocks := func(b ...agentrules.Block) {
		t.Helper()
		if _, _, err := app.Settings.Update("acme/app", func(st *settings.Settings) { st.AgentRules = b }); err != nil {
			t.Fatal(err)
		}
	}
	repoBlocks(
		agentrules.Block{Title: "Repo builders", Text: "R-build.", Roles: []string{"builder"}},
		agentrules.Block{Title: "Repo all", Text: "R-all."},
	)

	plan := startInfoAs(t, app, "s-00000000a7")
	for _, want := range []string{"S-all.", "S-plan.", "R-all."} {
		if !strings.Contains(plan.RoleText, want) {
			t.Errorf("planner role_text lacks %q:\n%s", want, plan.RoleText)
		}
	}
	if strings.Contains(plan.RoleText, "R-build.") {
		t.Errorf("planner role_text has a builder-only block:\n%s", plan.RoleText)
	}
	if i, j, k := strings.Index(plan.RoleText, "S-all."), strings.Index(plan.RoleText, "S-plan."), strings.Index(plan.RoleText, "R-all."); !(i < j && j < k) {
		t.Errorf("order is not server then repository: %d %d %d", i, j, k)
	}
	if !strings.HasPrefix(plan.RoleText, strings.TrimRight(prompts.Planner("acme/app", "", "", ""), "\n")) {
		t.Error("the role's own text no longer comes first")
	}
	build := startInfoAs(t, app, "s-00000000b1")
	if !strings.Contains(build.RoleText, "R-build.") || !strings.Contains(build.RoleText, "S-all.") || strings.Contains(build.RoleText, "S-plan.") {
		t.Errorf("builder role_text:\n%s", build.RoleText)
	}

	// Task and merge answers: no-role and builder/reviewer blocks, with roles.
	rp := app.rulesFor(context.Background(), "acme/app")
	var titles []string
	for _, r := range rp.Rules {
		titles = append(titles, r.Title)
		if r.Title == "Repo builders" && !reflect.DeepEqual(r.Roles, []string{"builder"}) {
			t.Errorf("roles = %v", r.Roles)
		}
	}
	if want := []string{"Server for all", "Repo builders", "Repo all"}; !reflect.DeepEqual(titles, want) {
		t.Errorf("answer rules = %v, want %v", titles, want)
	}

	// Editing a block changes the next start's role_text_version.
	repoBlocks(agentrules.Block{Title: "Repo all", Text: "R-all.", Roles: []string{"Builder", "builder"}})
	if v := startInfoAs(t, app, "s-00000000a7").RoleTextVersion; v == plan.RoleTextVersion {
		t.Error("role_text_version didn't change with the blocks")
	}
}

// With no roles anywhere, rules_version is what it was before roles existed.
func TestNoRolesKeepsRulesVersion(t *testing.T) {
	t.Parallel()
	_, app, _, _ := startInfoApp(t)
	app.Settings = &settings.Store{Base: app.Router.Config}
	want := agentrules.Version(agentrules.Stack(agentrules.Server(agentrules.Starter()), agentrules.Repository("acme/app", nil)), nil)
	if got := app.rulesFor(context.Background(), "acme/app").RulesVersion; got != want {
		t.Fatalf("rules_version = %q, want %q", got, want)
	}
}
