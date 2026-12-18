package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/approvals"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/ghapp"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/mergerule"
	"github.com/mergepace/mergepace/internal/settings"
)

func TestApproveThroughMergepace(t *testing.T) {
	t.Parallel()

	srv, app, h := mergeSite(t)
	saved := map[string]bool{}                            // the saved event log: agent → claimed in acme/app
	setModeForTest(t, app, "acme/app", settings.ModeFull) // not a new repository: it starts in Watch only (#1612)
	var dbMu sync.Mutex
	app.AgentClaimed = func(_ context.Context, repo, agent string) (bool, error) {
		dbMu.Lock()
		defer dbMu.Unlock()
		return saved[strings.ToLower(agent)], nil
	}
	approve := func(agent, head string) (int, map[string]any) {
		return post(t, srv.URL+"/api/v1/approve", "tok", `{"repo":"acme/app","pr":42,"agent":"`+agent+`","head":"`+head+`"}`)
	}
	ask := func() map[string]any { app.forgetPR("acme/app", 42); _, out := canMerge(t, srv.URL, 42); return out }

	// A builder that claimed any task here can't approve, whatever the pull
	// request says it fixes, and however it spaces or cases its name.
	app.Router.Leases.Grant("acme/app", "b1", "fix-login", []string{"web/**"}, time.Hour, time.Now())
	for _, name := range []string{"b1", " B1 "} {
		if code, out := approve(name, "abc123"); code != http.StatusConflict || !strings.Contains(out["error"].(string), "can't approve") {
			t.Fatalf("builder %q approving: %d %v", name, code, out)
		}
	}
	// So can't one that claimed before a restart (only the saved log knows).
	dbMu.Lock()
	saved["b0"] = true
	dbMu.Unlock()
	if code, _ := approve("b0", "abc123"); code != http.StatusConflict {
		t.Fatalf("earlier builder approving: %d", code)
	}
	// The commit must be named, and be the head.
	for _, head := range []string{"", "HEAD", "abc123; rm"} {
		if code, _ := approve("reviewer", head); code != http.StatusUnprocessableEntity {
			t.Fatalf("head %q: %d", head, code)
		}
	}
	if code, out := approve("reviewer", "def999"); code != http.StatusConflict || !strings.Contains(out["error"].(string), "changed") {
		t.Fatalf("stale head: %d %v", code, out)
	}
	// A short SHA that starts the head isn't "changed": it asks for the
	// full one, and approves nothing.
	if code, out := approve("reviewer", "abc1"); code != http.StatusConflict ||
		!strings.Contains(out["error"].(string), "Send the full SHA (6 characters)") || strings.Contains(out["error"].(string), "changed") {
		t.Fatalf("short head: %d %v", code, out)
	}
	// API names can't pose as connector sessions (login/name).
	if code, _ := approve("octo/reviewer", "abc123"); code != http.StatusUnprocessableEntity {
		t.Fatalf("slash name: %d", code)
	}
	if out := ask(); out["allowed"] != false {
		t.Fatalf("before approval: %v", out)
	}
	// A reviewer session approves the head commit: the rule is met.
	if code, out := approve("reviewer", "abc123"); code != http.StatusOK || out["status"] != "approved" {
		t.Fatalf("reviewer approving: %d %v", code, out)
	}
	out := ask()
	if out["allowed"] != true || !strings.Contains(out["why"].(string), "reviewer (through the server-wide access key)") {
		t.Fatalf("after approval: %v", out)
	}
	// If the reviewer later claims a task here, its approval stops counting.
	app.Router.Leases.Grant("acme/app", "reviewer", "other-task", nil, time.Hour, time.Now())
	if out := ask(); out["allowed"] != false {
		t.Fatalf("approval from an agent that then claimed work: %v", out)
	}
	h.mu.Lock()
	h.reviews = `[]`
	h.mu.Unlock()
	if code, _ := post(t, srv.URL+"/api/v1/approve", "", `{"repo":"acme/app","pr":42,"agent":"x","head":"abc123"}`); code != http.StatusUnauthorized {
		t.Fatalf("no token: %d", code)
	}
}

// The start ID a run Mergepace started carries in its name ("-s-7f3c") is
// ignored when checking whether the approving session ever claimed a task
// here, in both directions: from claims held now and from recent events
// (the saved log is store.AgentClaimed's test). A name that only looks like
// it has a start ID stays whole.
func TestApproveIgnoresStartID(t *testing.T) {
	t.Parallel()

	srv, app, _ := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	approve := func(agent string) (int, map[string]any) {
		return post(t, srv.URL+"/api/v1/approve", "tok", `{"repo":"acme/app","pr":42,"agent":"`+agent+`","head":"abc123"}`)
	}
	now := time.Now()
	app.Router.Leases.Grant("acme/app", "builder-a-s-1111", "#5", []string{"web/**"}, time.Hour, now)
	app.Router.Leases.Grant("acme/app", "builder-b", "#6", []string{"api/**"}, time.Hour, now)
	// Claims through a key, so only the names refuse the server-wide access
	// key here (its own claims are TestSharedKeyClaimRefuses's).
	app.Events.Add(events.Event{At: now, Repo: "acme/app", Kind: events.ClaimGranted, Agent: "builder-c-s-1111", Task: "#7", Holder: "n-builder"})
	app.Events.Add(events.Event{At: now, Repo: "acme/app", Kind: events.ClaimGranted, Agent: "builder-d", Task: "#8", Holder: "n-builder"})
	app.Events.Add(events.Event{At: now, Repo: "acme/app", Kind: events.ClaimGranted, Agent: "reviewer-s-a", Task: "#9", Holder: "n-builder"})
	for _, name := range []string{
		"builder-a-s-2222", "builder-a", " Builder-A-S-ABCD ", // claim held now under another start ID
		"builder-b-s-2222",              // claim held now with none
		"builder-c-s-2222", "builder-c", // recent event under another start ID
		"builder-d-s-2222", // recent event with none
	} {
		if code, out := approve(name); code != http.StatusConflict || !strings.Contains(out["error"].(string), "can't approve") {
			t.Errorf("%q approving: %d %v, want refused", name, code, out)
		}
	}
	// reviewer-s-a only looks like it has a start ID: "reviewer" never
	// claimed anything here.
	if code, out := approve("reviewer"); code != http.StatusOK || out["status"] != "approved" {
		t.Fatalf("reviewer approving: %d %v", code, out)
	}
}

// Names Unicode case folding calls equal are the same agent, as they were
// before start IDs were ignored: a claim under one refuses an approval
// under the other.
func TestApproveFoldsCase(t *testing.T) {
	t.Parallel()

	srv, app, _ := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	approve := func(agent string) (int, map[string]any) {
		return post(t, srv.URL+"/api/v1/approve", "tok", `{"repo":"acme/app","pr":42,"agent":"`+agent+`","head":"abc123"}`)
	}
	now := time.Now()
	for claimed, asks := range map[string]string{
		"builder-a-s-1111": "builder-a-ſ-1111",
		"ΟΔΟΣ":             "οδος",
		"rev-σ":            "rev-ς",
		"µ":                "μ",
	} {
		app.Router.Leases.Grant("acme/app", claimed, "#5-"+claimed, []string{"x/" + claimed + "/**"}, time.Hour, now)
		if code, out := approve(asks); code != http.StatusConflict || !strings.Contains(out["error"].(string), "can't approve") {
			t.Errorf("%q approving after %q claimed: %d %v, want refused", asks, claimed, code, out)
		}
	}
	// Different names still approve.
	if code, out := approve("reviewer-2"); code != http.StatusOK || out["status"] != "approved" {
		t.Fatalf("reviewer-2 approving: %d %v", code, out)
	}
}

func TestApprovalsNeedClaimHistory(t *testing.T) {
	t.Parallel()

	srv, app, _ := mergeSite(t)
	setModeForTest(t, app, "acme/app", settings.ModeFull) // not a new repository: it starts in Watch only (#1612)
	ask := func() map[string]any { app.forgetPR("acme/app", 42); _, out := canMerge(t, srv.URL, 42); return out }
	// No saved event log (no database): nobody can approve through Mergepace.
	app.AgentClaimed = nil
	if code, out := post(t, srv.URL+"/api/v1/approve", "tok", `{"repo":"acme/app","pr":42,"agent":"reviewer","head":"abc123"}`); code != http.StatusConflict || !strings.Contains(out["error"].(string), "database") {
		t.Fatalf("approving without history: %d %v", code, out)
	}
	// An approval made earlier doesn't count while the history is unknown.
	app.Approvals.Add(approvals.Approval{Repo: "acme/app", PR: 42, SHA: "abc123", Agent: "reviewer", At: time.Now(), TokenNonce: approvals.SharedToken})
	if out := ask(); out["allowed"] != false {
		t.Fatalf("approval counted without history: %v", out)
	}
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, errors.New("db down") }
	if out := ask(); out["allowed"] != false {
		t.Fatalf("approval counted with the database down: %v", out)
	}
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	if out := ask(); out["allowed"] != true {
		t.Fatalf("approval with history: %v", out)
	}
}

func TestTrustedReviewerAccounts(t *testing.T) {
	t.Parallel()

	srv, app, h := mergeSite(t)
	ask := func() map[string]any { app.forgetPR("acme/app", 42); _, out := canMerge(t, srv.URL, 42); return out }
	h.mu.Lock()
	h.reviews = `[{"state":"APPROVED","commit_id":"abc123","user":{"login":"coderabbitai[bot]"}}]`
	h.mu.Unlock()
	if out := ask(); out["allowed"] != false {
		t.Fatalf("an untrusted bot's approval counted: %v", out)
	}
	p := mergerule.Default()
	p.Reviewers = []string{"coderabbitai[bot]"}
	st := settings.From("acme/app", app.Settings.Base)
	st.Merge, st.UpdatedAt = &p, time.Now()
	if err := app.Settings.Set(st); err != nil {
		t.Fatal(err)
	}
	if out := ask(); out["allowed"] != true || !strings.Contains(out["why"].(string), "coderabbitai[bot]") {
		t.Fatalf("trusted reviewer: %v", out)
	}
	// It counts as a reviewer agent, never as a person.
	p.Rules = nil
	p.Default = mergerule.Outcome{Kind: mergerule.People, People: 1}
	st.Merge = &p
	app.Settings.Set(st)
	if out := ask(); out["allowed"] != false {
		t.Fatalf("a reviewer account counted as a person: %v", out)
	}
	// A later review that isn't an approval withdraws it.
	p = mergerule.Default()
	p.Reviewers = []string{"coderabbitai[bot]"}
	st.Merge = &p
	app.Settings.Set(st)
	h.mu.Lock()
	h.reviews = `[{"state":"APPROVED","commit_id":"abc123","user":{"login":"coderabbitai[bot]"}},{"state":"CHANGES_REQUESTED","commit_id":"abc123","user":{"login":"coderabbitai[bot]"}}]`
	h.mu.Unlock()
	if out := ask(); out["allowed"] != false {
		t.Fatalf("withdrawn approval counted: %v", out)
	}
	// Bad logins are refused.
	p.Reviewers = []string{"not a login"}
	if p.Validate() == nil {
		t.Fatal("bad reviewer login accepted")
	}
}

func TestTwoReviewerAgents(t *testing.T) {
	t.Parallel()

	srv, app, h := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	ask := func() map[string]any { app.forgetPR("acme/app", 42); _, out := canMerge(t, srv.URL, 42); return out }
	set := func(f func()) { h.mu.Lock(); f(); h.mu.Unlock() }
	p := mergerule.Policy{Default: mergerule.Outcome{Kind: mergerule.ReviewerAgent, Reviewers: 2}, Reviewers: []string{"coderabbitai[bot]"}}
	st := settings.From("acme/app", app.Settings.Base)
	st.Merge, st.UpdatedAt = &p, time.Now()
	if err := app.Settings.Set(st); err != nil {
		t.Fatal(err)
	}
	waiting := func(what string, so int) {
		t.Helper()
		out := ask()
		want := "2 reviewer agents approve (" + fmtInt(so) + " so far)"
		wantNeeds := "Waiting for 2 reviewer agents to approve (" + fmtInt(so) + " so far)"
		if out["allowed"] != false || !strings.Contains(out["why"].(string), want) || !strings.Contains(out["needs"].(string), wantNeeds) {
			t.Fatalf("%s: %v", what, out)
		}
	}
	waiting("nobody yet", 0)

	// The same session approving twice (any case or spacing) counts once.
	for _, name := range []string{"reviewer", " Reviewer "} {
		if code, out := post(t, srv.URL+"/api/v1/approve", "tok", `{"repo":"acme/app","pr":42,"agent":"`+name+`","head":"abc123"}`); code != http.StatusOK {
			t.Fatalf("approving as %q: %d %v", name, code, out)
		}
	}
	app.Approvals.Add(approvals.Approval{Repo: "acme/app", PR: 42, SHA: "abc123", Agent: "reviewer ", At: time.Now()})
	waiting("one session, three approvals", 1)

	// A second, different reviewer meets it.
	set(func() { h.comments = `[{"body":"Review on abc123: Approve","user":{"login":"rev"}}]` })
	out := ask()
	why, _ := out["why"].(string)
	if out["allowed"] != true || !strings.Contains(why, "reviewer (through the server-wide access key)") || !strings.Contains(why, "rev") || out["needs"] != nil {
		t.Fatalf("two reviewers: %v", out)
	}
}

func TestTwoReviewerAgentsDistinctAccounts(t *testing.T) {
	t.Parallel()

	srv, app, h := mergeSite(t)
	ask := func() map[string]any { app.forgetPR("acme/app", 42); _, out := canMerge(t, srv.URL, 42); return out }
	set := func(f func()) { h.mu.Lock(); f(); h.mu.Unlock() }
	p := mergerule.Policy{Default: mergerule.Outcome{Kind: mergerule.ReviewerAgent, Reviewers: 2}, Reviewers: []string{"coderabbitai[bot]"}}
	st := settings.From("acme/app", app.Settings.Base)
	st.Merge, st.UpdatedAt = &p, time.Now()
	if err := app.Settings.Set(st); err != nil {
		t.Fatal(err)
	}
	// One account approving on GitHub and also commenting counts once.
	set(func() {
		h.reviews = `[{"state":"APPROVED","commit_id":"abc123","user":{"login":"rev"}}]`
		h.comments = `[{"body":"Review on abc123: Approve","user":{"login":"rev"}},{"body":"Review on abc123: Approve","user":{"login":"Rev"}}]`
	})
	if out := ask(); out["allowed"] != false || !strings.Contains(out["why"].(string), "(1 so far)") {
		t.Fatalf("one account twice: %v", out)
	}
	// A trusted reviewer account is a second identity.
	set(func() {
		h.reviews = `[{"state":"APPROVED","commit_id":"abc123","user":{"login":"rev"}},{"state":"APPROVED","commit_id":"abc123","user":{"login":"coderabbitai[bot]"}}]`
	})
	if out := ask(); out["allowed"] != true || !strings.Contains(out["why"].(string), "coderabbitai[bot]") {
		t.Fatalf("person and trusted account: %v", out)
	}
	// Two people approving on GitHub meet it too.
	set(func() {
		h.reviews = `[{"state":"APPROVED","commit_id":"abc123","user":{"login":"rev"}},{"state":"APPROVED","commit_id":"abc123","user":{"login":"lead"}}]`
		h.comments = `[]`
	})
	if out := ask(); out["allowed"] != true {
		t.Fatalf("two people: %v", out)
	}
	// An approval of an older commit doesn't count.
	set(func() {
		h.reviews = `[{"state":"APPROVED","commit_id":"abc123","user":{"login":"rev"}},{"state":"APPROVED","commit_id":"old999","user":{"login":"lead"}}]`
	})
	if out := ask(); out["allowed"] != false || !strings.Contains(out["why"].(string), "(1 so far)") {
		t.Fatalf("old commit counted: %v", out)
	}
}

// An account and its own sessions through Mergepace are one reviewer: "rev"
// approving on GitHub, by comment or as a trusted account, plus the session
// "rev/reviewer", counts 1. Two sessions of the same account count 1 too
// (#1633); a session of another account is a second reviewer.
func TestReviewerAccountAndItsSessionsCountOnce(t *testing.T) {
	t.Parallel()

	srv, app, h := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	ask := func() map[string]any { app.forgetPR("acme/app", 42); _, out := canMerge(t, srv.URL, 42); return out }
	set := func(f func()) { h.mu.Lock(); f(); h.mu.Unlock() }
	policy := func(trusted ...string) {
		t.Helper()
		p := mergerule.Policy{Default: mergerule.Outcome{Kind: mergerule.ReviewerAgent, Reviewers: 2}, Reviewers: trusted}
		st := settings.From("acme/app", app.Settings.Base)
		st.Merge, st.UpdatedAt = &p, time.Now()
		if err := app.Settings.Set(st); err != nil {
			t.Fatal(err)
		}
	}
	oneSoFar := func(what string) {
		t.Helper()
		out := ask()
		why, _ := out["why"].(string)
		if out["allowed"] != false || !strings.Contains(why, "(1 so far)") {
			t.Fatalf("%s: %v", what, out)
		}
	}
	app.Approvals.Add(approvals.Approval{Repo: "acme/app", PR: 42, SHA: "abc123", Agent: "rev/reviewer", At: time.Now(), MakerID: 7})

	// Session plus the same account's comment.
	policy()
	set(func() { h.comments = `[{"body":"Review on abc123: Approve","user":{"login":"rev"}}]` })
	oneSoFar("session and the same account's comment")

	// Session plus the same account's approval on GitHub.
	set(func() {
		h.comments = `[]`
		h.reviews = `[{"state":"APPROVED","commit_id":"abc123","user":{"login":"rev"}}]`
	})
	oneSoFar("session and the same account's review")

	// Session plus the same account as a trusted reviewer account.
	policy("rev")
	oneSoFar("session and the same trusted account's review")

	// A second session of the same account is the same reviewer.
	app.Approvals.Add(approvals.Approval{Repo: "acme/app", PR: 42, SHA: "abc123", Agent: "rev/second", At: time.Now(), MakerID: 7})
	oneSoFar("two sessions of one account")
	// A session of another account is a second reviewer.
	app.Approvals.Add(approvals.Approval{Repo: "acme/app", PR: 42, SHA: "abc123", Agent: "lead/second", At: time.Now(), MakerID: 8})
	out := ask()
	why, _ := out["why"].(string)
	if out["allowed"] != true || !strings.Contains(why, "rev/reviewer (through Mergepace)") || !strings.Contains(why, "lead/second (through Mergepace)") {
		t.Fatalf("sessions of two accounts: %v", out)
	}
}

func TestReviewerTally(t *testing.T) {
	t.Parallel()

	var tl reviewerTally
	tl.addAccount("Rev")
	if tl.count() != 1 || !tl.has("rev") {
		t.Fatalf("account: %d", tl.count())
	}
	tl.addSession("rev/a")
	tl.addSession(" REV/a ")
	if tl.count() != 1 {
		t.Fatalf("account and one session: %d %v", tl.count(), tl.list())
	}
	tl.addSession("rev/b")    // another session of the same account: the same reviewer (#1633)
	tl.addSession("reviewer") // no login in front: says nothing about whose it is, adds nothing
	tl.addAccount("lead")
	if tl.count() != 2 {
		t.Fatalf("count: %d %v", tl.count(), tl.list())
	}
	// A token made by rev joins rev's group, once whatever names it sends;
	// the server-wide access key is a reviewer of its own.
	tl.addApproval(approvals.Approval{Agent: "rev/x", TokenNonce: "n1", MakerID: 5})
	tl.addApproval(approvals.Approval{Agent: "rev/y", TokenNonce: "n1", MakerID: 5})
	tl.addApproval(approvals.Approval{Agent: "lead", TokenNonce: approvals.SharedToken})
	tl.addApproval(approvals.Approval{Agent: "ghost"}) // unbound bare name: doesn't count
	if tl.count() != 4 {
		t.Fatalf("count with tokens: %d %v", tl.count(), tl.list())
	}
	want := []string{"rev/a, rev/b (through Mergepace)", "x, y (through an access key made by rev)", "lead", "lead (through the server-wide access key)"}
	if got := tl.list(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("list: %v", got)
	}
}

// A bare agent name sent through a token never joins the GitHub account
// with that login: only connector sessions (login/name, from the signed-in
// account) do. So "lead" approving on GitHub and the server-wide access key sending
// "lead" are 2 reviewers, and lead's own comment still counts as lead's.
func TestBareNameThroughTokenDoesNotJoinAnAccount(t *testing.T) {
	t.Parallel()

	var tl reviewerTally
	tl.addApproval(approvals.Approval{Agent: "lead", TokenNonce: approvals.SharedToken})
	if tl.has("lead") {
		t.Fatal("a bare name through the server-wide access key joined the account lead")
	}
	tl.addApproval(approvals.Approval{Agent: "rev/lead", TokenNonce: "n1", MakerID: 5})
	if tl.has("lead") || !tl.has("rev") {
		t.Fatalf("a name through rev's token joined lead, or not rev: %v", tl.list())
	}

	srv, app, h := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	ask := func() map[string]any { app.forgetPR("acme/app", 42); _, out := canMerge(t, srv.URL, 42); return out }
	p := mergerule.Policy{Default: mergerule.Outcome{Kind: mergerule.ReviewerAgent, Reviewers: 2}}
	st := settings.From("acme/app", app.Settings.Base)
	st.Merge, st.UpdatedAt = &p, time.Now()
	if err := app.Settings.Set(st); err != nil {
		t.Fatal(err)
	}
	if code, out := post(t, srv.URL+"/api/v1/approve", "tok", `{"repo":"acme/app","pr":42,"agent":"lead","head":"abc123"}`); code != http.StatusOK {
		t.Fatalf("approving as lead through the server-wide access key: %d %v", code, out)
	}
	if out := ask(); out["allowed"] != false || !strings.Contains(out["why"].(string), "(1 so far)") {
		t.Fatalf("the server-wide access key alone: %v", out)
	}
	h.mu.Lock()
	h.comments = `[{"body":"Review on abc123: Approve","user":{"login":"lead"}}]`
	h.mu.Unlock()
	out := ask()
	why, _ := out["why"].(string)
	if out["allowed"] != true || !strings.Contains(why, "lead (through the server-wide access key)") {
		t.Fatalf("lead's comment plus the server-wide access key's \"lead\": %v", out)
	}
}

// Approvals stored before they were bound to a token, whose agent has no
// "/", can't be told apart from made-up names: they stop counting.
// Connector sessions (login/name) count as before.
func TestUnboundBareApprovalsStopCounting(t *testing.T) {
	t.Parallel()

	srv, app, _ := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	ask := func() map[string]any { app.forgetPR("acme/app", 42); _, out := canMerge(t, srv.URL, 42); return out }
	app.Approvals.Add(approvals.Approval{Repo: "acme/app", PR: 42, SHA: "abc123", Agent: "reviewer", At: time.Now()})
	if out := ask(); out["allowed"] != false {
		t.Fatalf("an unbound bare approval counted: %v", out)
	}
	app.Approvals.Add(approvals.Approval{Repo: "acme/app", PR: 42, SHA: "abc123", Agent: "rev/reviewer", At: time.Now(), MakerID: 7})
	if out := ask(); out["allowed"] != true || !strings.Contains(out["why"].(string), "rev/reviewer (through Mergepace)") {
		t.Fatalf("a connector session's approval: %v", out)
	}
}

// Claim histories are looked up only until enough reviewers approved, each
// session once, and a failed lookup keeps the sessions already counted.
func TestMergepaceApprovalsLookups(t *testing.T) {
	t.Parallel()

	_, app, _ := mergeSite(t)
	var looked []string
	app.AgentClaimed = func(_ context.Context, _, agent string) (bool, error) {
		looked = append(looked, agent)
		switch agent {
		case "octo/broken":
			return false, errors.New("event log down")
		case "octo/builder":
			return true, nil
		}
		return false, nil
	}
	// Each from its own account here, so one account's sessions counting
	// once (#1633) doesn't skip any.
	for i, a := range []string{"octo/builder", "octo/good", " OCTO/builder ", "octo/broken", "octo/later"} {
		app.Approvals.Add(approvals.Approval{Repo: "acme/app", PR: 42, SHA: "abc123", Agent: a, At: time.Now(), MakerID: int64(i + 1)})
	}
	run := func(need int) []string {
		looked = nil
		var got []string
		app.mergepaceApprovalsOn(context.Background(), "acme/app", 42, "abc123", nil, everyoneWrites, nil, func(a approvals.Approval) bool {
			got = append(got, a.Agent)
			return len(got) >= need
		})
		return got
	}
	// Enough after the first good session: nothing more is looked up.
	// An owned name is looked up under its bare name too (claimedUnder).
	if got := run(1); strings.Join(got, ",") != "octo/good" || strings.Join(looked, ",") != "octo/builder,octo/good,good" {
		t.Fatalf("need 1: got %v, looked up %v", got, looked)
	}
	// A failed lookup stops there, but the good session before it counts;
	// the session that claimed is looked up once, not twice.
	if got := run(3); strings.Join(got, ",") != "octo/good" || strings.Join(looked, ",") != "octo/builder,octo/good,good,octo/broken" {
		t.Fatalf("need 3: got %v, looked up %v", got, looked)
	}
}

// Two maker-less tokens sending "x-s-1111" and "x-s-2222" are one stable
// name: seen counts it once, and its claim history is looked up once.
func TestMergepaceApprovalsSameStableNameOnce(t *testing.T) {
	t.Parallel()

	_, app, _ := mergeSite(t)
	var looked []string
	app.AgentClaimed = func(_ context.Context, _, agent string) (bool, error) {
		looked = append(looked, agent)
		return false, nil
	}
	app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	holdKeys(t, app, "n1", "n2")
	for i, a := range []string{"x-s-1111", "x-s-2222"} {
		app.Approvals.Add(approvals.Approval{Repo: "acme/app", PR: 42, SHA: "abc123", Agent: a, At: time.Now(), TokenNonce: fmt.Sprintf("n%d", i+1)})
	}
	var got []string
	app.mergepaceApprovalsOn(context.Background(), "acme/app", 42, "abc123", nil, everyoneWrites, nil, func(a approvals.Approval) bool {
		got = append(got, a.Agent)
		return false
	})
	if len(got) != 1 || got[0] != "x-s-1111" || strings.Join(looked, ",") != "x-s-1111" {
		t.Fatalf("got %v, looked up %v", got, looked)
	}
}

// An upper-case SHA is the same commit: it is approved, and recorded in
// lower case.
func TestApproveUpperCaseHead(t *testing.T) {
	srv, app, _ := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	code, out := post(t, srv.URL+"/api/v1/approve", "tok", `{"repo":"acme/app","pr":42,"agent":"reviewer","head":"ABC123"}`)
	if code != http.StatusOK || out["head"] != "abc123" {
		t.Fatalf("upper-case head: %d %v", code, out)
	}
	if got := app.Approvals.For("acme/app", 42, "abc123"); len(got) != 1 {
		t.Fatalf("approvals for abc123: %v", got)
	}
}

// #3723: approve_pr takes the reviewer's principle answers and stores them
// with the approval. A list it can't keep whole (a result other than pass
// or fail, a missing id, a reason over its limit) is refused and records
// nothing. Approving the same commit again keeps the first approval with
// its answers, and the answer says the new ones weren't recorded.
func TestApprovePRStoresPrincipleAnswers(t *testing.T) {
	t.Parallel()
	_, app, _ := mergeSite(t)
	app.App = ghapp.New(99, testAppKey(t), app.GitHub.BaseURL) // the connector checks access through the GitHub App
	app.App.HTTP = app.GitHub.HTTP
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	approve := mcpTool(t, app, "approve_pr")
	octo := connectorCtx("octo", 1) // the one the fake GitHub lets in
	call := func(principles string) (map[string]any, error) {
		out, err := approve(octo, `{"repo":"acme/app","agent":"reviewer-1","pr":42,"head":"abc123","principles":`+principles+`}`)
		m, _ := out.(map[string]any)
		return m, err
	}
	for _, bad := range []string{
		`[{"id":"repo:p1","result":"maybe"}]`,
		`[{"id":"","result":"pass"}]`,
		`[{"id":"repo p1","result":"pass"}]`,
		`[{"id":"repo:p1","result":"fail","reason":"` + strings.Repeat("x", approvals.MaxAnswerReason+1) + `"}]`,
	} {
		if _, err := call(bad); err == nil {
			t.Fatalf("%s: taken", bad)
		}
	}
	if got := app.Approvals.For("acme/app", 42, "abc123"); len(got) != 0 {
		t.Fatalf("a refused list recorded %+v", got)
	}
	out, err := call(`[{"id":"repo:p1","result":"Pass","reason":"dropped on a pass"},{"id":"org:p1","result":"fail","reason":"calls\nout"}]`)
	if err != nil || out["principles_note"] != nil {
		t.Fatalf("approve_pr: %v %v", out, err)
	}
	want := []approvals.Answer{{ID: "repo:p1", Result: "pass"}, {ID: "org:p1", Result: "fail", Reason: "calls out"}}
	got := app.Approvals.For("acme/app", 42, "abc123")
	if len(got) != 1 || !reflect.DeepEqual(got[0].Principles, want) {
		t.Fatalf("recorded %+v, want answers %+v", got, want)
	}
	// Again with other answers: the first stays.
	out, err = call(`[{"id":"repo:p1","result":"fail","reason":"on second look"}]`)
	if err != nil || out["principles_note"] != principlesKeptNote {
		t.Fatalf("again: %v %v", out, err)
	}
	if got := app.Approvals.For("acme/app", 42, "abc123"); len(got) != 1 || !reflect.DeepEqual(got[0].Principles, want) {
		t.Fatalf("after approving again %+v", got)
	}
	// The same answers again say nothing more.
	if out, err := call(`[{"id":"repo:p1","result":"pass"},{"id":"org:p1","result":"fail","reason":"calls out"}]`); err != nil || out["principles_note"] != nil {
		t.Fatalf("same answers: %v %v", out, err)
	}
}

// The approve_pr answer carries the references its rules_version covers the
// pins of, as can_merge lists them, and leaves them out with the rules
// when the caller already has that version (#4959).
func TestApproveAnswerCarriesReferences(t *testing.T) {
	t.Parallel()
	app, _ := refsApp(t, "write")
	ctx := connectorCtx("octo", 1)
	rp := app.rulesFor(ctx, "acme/app")
	if len(rp.References) == 0 {
		t.Fatal("no references in force: the test can't tell")
	}
	a := approvals.Approval{Repo: "acme/app", PR: 7, SHA: strings.Repeat("a", 40), Agent: "octo/rev-1"}
	out := app.approveAnswerRules(ctx, a, rp, "")
	refs, _ := out["references"].([]referenceOut)
	if out["rules_version"] != rp.RulesVersion || !sameIDs(refIDs(refs), refIDs(rp.References)...) {
		t.Fatalf("answer has references %v with rules_version %v, want %v with %q", out["references"], out["rules_version"], refIDs(rp.References), rp.RulesVersion)
	}
	same := app.approveAnswerRules(ctx, a, rp, rp.RulesVersion)
	if _, has := same["references"]; has || same["rules_unchanged"] != true {
		t.Fatalf("unchanged rules: %v", same)
	}
}

func TestARoleNamesRolesInWords(t *testing.T) {
	t.Parallel()
	for role, want := range map[launcher.Role]string{
		launcher.RoleBuilder:  "a builder",
		launcher.RoleImprover: "an improver",
		launcher.RoleQA:       "a QA tester",
		launcher.RoleSecurity: "a security reviewer",
	} {
		if got := aRole(role); got != want {
			t.Errorf("aRole(%q) = %q, want %q", role, got, want)
		}
	}
}
