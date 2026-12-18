package web

import (
	"context"
	"testing"

	"github.com/mergepace/mergepace/internal/agentrules"
	"github.com/mergepace/mergepace/internal/settings"
)

// A call that sends the rules_version in force gets no rules, only that
// version and the word that they are unchanged (#3143).
func TestRulesUnlessSent(t *testing.T) {
	t.Parallel()
	rules := agentrules.Stack(agentrules.Server(agentrules.Starter()))
	rp := rulesPart{Rules: rules, RulesVersion: agentrules.Version(rules, nil), RulesNote: agentrules.Note}

	if got := rp.unlessSent(""); len(got.Rules) == 0 || got.RulesUnchanged {
		t.Fatalf("nothing sent: %+v, want the rules", got)
	}
	if got := rp.unlessSent("old"); len(got.Rules) == 0 || got.RulesUnchanged {
		t.Fatalf("an old version: %+v, want the rules", got)
	}
	got := rp.unlessSent(" " + rp.RulesVersion + " ")
	if len(got.Rules) != 0 || !got.RulesUnchanged || got.RulesVersion != rp.RulesVersion || got.RulesNote != rulesUnchangedNote {
		t.Fatalf("the current version: %+v, want no rules and unchanged", got)
	}
	// A warning in the note (own rules unread) always comes with the rules.
	warn := rp
	warn.RulesNote += " " + agentRulesUnread
	if got := warn.unlessSent(warn.RulesVersion); len(got.Rules) == 0 || got.RulesUnchanged {
		t.Fatalf("with a warning: %+v, want the rules", got)
	}
}

// next_task through the API leaves the rules out for the version in force,
// and sends them again once the rules change.
func TestAPINextLeavesOutUnchangedRules(t *testing.T) {
	t.Parallel()
	srv, app, done := countingAPIServer(t, "secret", nil)
	defer done()
	app.Settings = &settings.Store{Base: app.Router.Config}
	setModeForTest(t, app, "acme/app", settings.ModeFull) // not a new repository: it starts in Watch only (#1612)

	_, out := post(t, srv.URL+"/api/v1/next", "secret", `{"repo":"acme/app","agent":"b1"}`)
	_, v1 := ruleTitles(t, out)

	// Asking again while holding the task renews it.
	_, out = post(t, srv.URL+"/api/v1/next", "secret", `{"repo":"acme/app","agent":"b1","rules_version":"`+v1+`"}`)
	if out["status"] != "assigned" || out["rules"] != nil || out["rules_unchanged"] != true || out["rules_version"] != v1 {
		t.Fatalf("same version: %v, want assigned, no rules, unchanged", out)
	}
	if note, _ := out["rules_note"].(string); note != rulesUnchangedNote {
		t.Fatalf("rules_note = %q", note)
	}

	if _, _, err := app.Settings.Update("acme/app", func(st *settings.Settings) {
		st.AgentRules = []agentrules.Block{{Title: "New rule", Text: "Added later."}}
	}); err != nil {
		t.Fatal(err)
	}
	_, out = post(t, srv.URL+"/api/v1/next", "secret", `{"repo":"acme/app","agent":"b1","rules_version":"`+v1+`"}`)
	got, v2 := ruleTitles(t, out)
	if v2 == v1 || len(got) == 0 || out["rules_unchanged"] != nil {
		t.Fatalf("changed rules: %v version %q, want them sent whole", got, v2)
	}
}

// The approval answer leaves the rules out the same way, and still names
// the version recorded.
func TestApproveAnswerLeavesOutUnchangedRules(t *testing.T) {
	t.Parallel()
	_, app, _ := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.Settings = &settings.Store{Base: app.Router.Config}
	ctx := connectorCtx("octo", 1)
	a, rules, err := app.approveBoundRules(ctx, "acme/app", 42, "octo/reviewer-s-1111", "abc123", connectorBinding(ctx))
	if err != nil {
		t.Fatal(err)
	}
	out := app.approveAnswerRules(ctx, a, rules, a.RulesVersion)
	if out["rules"] != nil || out["rules_unchanged"] != true || out["rules_version"] != a.RulesVersion {
		t.Fatalf("same version: %v", out)
	}
	if out := app.approveAnswerRules(ctx, a, rules, ""); out["rules"] == nil {
		t.Fatalf("nothing sent: %v, want the rules", out)
	}
}
