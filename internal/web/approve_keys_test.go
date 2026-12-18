package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/approvals"
	"github.com/mergepace/mergepace/internal/auth"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/ghapp"
	"github.com/mergepace/mergepace/internal/lease"
	"github.com/mergepace/mergepace/internal/mergerule"
	"github.com/mergepace/mergepace/internal/settings"
)

// A name already stored with another binding can't approve again through
// a different key: the API says so instead of answering "approved" while
// the approval is dropped. The same key approving again is still fine.
func TestApproveSameNameOtherKey(t *testing.T) {
	t.Parallel()

	srv, app, _ := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	now := time.Now()
	approve := func(tok string) (int, map[string]any) {
		return post(t, srv.URL+"/api/v1/approve", tok, `{"repo":"acme/app","pr":42,"agent":"reviewer","head":"abc123"}`)
	}
	// Two keys of the same maker: both store rev/reviewer.
	first, _, _ := listed(t, app)(app.Tokens.MakeBy("acme/app", "rev", 5, now))
	second, _, _ := listed(t, app)(app.Tokens.MakeBy("acme/app", "rev", 5, now))
	if code, out := approve(first); code != http.StatusOK || out["agent"] != "rev/reviewer" {
		t.Fatalf("first key: %d %v", code, out)
	}
	if code, out := approve(first); code != http.StatusOK {
		t.Fatalf("first key again: %d %v", code, out)
	}
	code, out := approve(second)
	if code != http.StatusConflict || out["error"] != "Another access key already approved this commit as rev/reviewer: use a different agent name." {
		t.Fatalf("second key under the same name: %d %v", code, out)
	}
	// The server-wide access key, then a key made without sign-in: both keep "reviewer".
	if code, out := approve("tok"); code != http.StatusOK || out["agent"] != "reviewer" {
		t.Fatalf("server-wide access key: %d %v", code, out)
	}
	nobody, _, _ := listed(t, app)(app.Tokens.Make("acme/app", "", now))
	code, out = approve(nobody)
	if code != http.StatusConflict || out["error"] != "Another access key already approved this commit as reviewer: use a different agent name." {
		t.Fatalf("key without a maker under the server-wide access key's name: %d %v", code, out)
	}
	got := app.Approvals.For("acme/app", 42, "abc123")
	if len(got) != 2 || got[0].MakerID != 5 || got[1].TokenNonce != approvals.SharedToken {
		t.Fatalf("stored: %+v", got)
	}
	// A connector session holding the name first.
	if _, err := app.approve(connectorCtx("lead", 9), "acme/app", 42, "lead/reviewer", "abc123"); err != nil {
		t.Fatal(err)
	}
	lead, _, _ := listed(t, app)(app.Tokens.MakeBy("acme/app", "lead", 9, now))
	code, out = approve(lead)
	if code != http.StatusConflict || out["error"] != "A connector session already approved this commit as lead/reviewer: use a different agent name." {
		t.Fatalf("key under a connector session's name: %d %v", code, out)
	}
}

// Reviewers Mergepace starts get a new start ID each run, and the count
// at merge time treats one stable name as one reviewer: another key under
// the same stable name is refused, the same key with a new start ID isn't.
func TestApproveSameNameOtherStartID(t *testing.T) {
	t.Parallel()

	srv, app, _ := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	now := time.Now()
	approve := func(tok, agent string) (int, map[string]any) {
		return post(t, srv.URL+"/api/v1/approve", tok, `{"repo":"acme/app","pr":42,"agent":"`+agent+`","head":"abc123"}`)
	}
	first, _, _ := listed(t, app)(app.Tokens.MakeBy("acme/app", "rev", 5, now))
	second, _, _ := listed(t, app)(app.Tokens.MakeBy("acme/app", "rev", 5, now))
	if code, out := approve(first, "reviewer-s-1111"); code != http.StatusOK {
		t.Fatalf("first key: %d %v", code, out)
	}
	if code, out := approve(first, "reviewer-s-3333"); code != http.StatusOK {
		t.Fatalf("first key, new start ID: %d %v", code, out)
	}
	code, out := approve(second, "reviewer-s-2222")
	if code != http.StatusConflict || out["error"] != "Another access key already approved this commit as rev/reviewer-s-1111: use a different agent name." {
		t.Fatalf("second key, same stable name: %d %v", code, out)
	}
	if got := app.Approvals.For("acme/app", 42, "abc123"); len(got) != 1 || got[0].Agent != "rev/reviewer-s-1111" {
		t.Fatalf("stored: %+v", got)
	}
}

// Names sent through a token that already counts are skipped before any
// lookup, so they don't use up maxSessionChecks: another reviewer after
// them still counts.
func TestMergepaceApprovalsTokenNamesSkipped(t *testing.T) {
	t.Parallel()

	for _, n := range []int{12, maxSessionChecks + 5} {
		_, app, _ := mergeSite(t)
		var looked []string
		app.AgentClaimed = func(_ context.Context, _, agent string) (bool, error) {
			looked = append(looked, agent)
			return false, nil
		}
		app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
		holdKeys(t, app, "key1")
		for i := range n {
			app.Approvals.Add(approvals.Approval{Repo: "acme/app", PR: 42, SHA: "abc123", Agent: fmt.Sprintf("r%d", i+1), At: time.Now(), TokenNonce: "key1"})
		}
		app.Approvals.Add(approvals.Approval{Repo: "acme/app", PR: 42, SHA: "abc123", Agent: "octo/other", At: time.Now(), MakerID: 1})
		var got []string
		app.mergepaceApprovalsOn(context.Background(), "acme/app", 42, "abc123", nil, everyoneWrites, nil, func(a approvals.Approval) bool {
			got = append(got, a.Agent)
			return len(got) >= 2
		})
		if strings.Join(got, ",") != "r1,octo/other" || strings.Join(looked, ",") != "r1,octo/other,other" {
			t.Fatalf("%d names: got %v, looked up %v", n, got, looked)
		}
	}
	// A name through the token that claimed doesn't make it count: the
	// next name through it is still looked up.
	_, app, _ := mergeSite(t)
	app.AgentClaimed = func(_ context.Context, _, agent string) (bool, error) { return agent == "r1", nil }
	app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	holdKeys(t, app, "key1")
	for _, a := range []string{"r1", "r2"} {
		app.Approvals.Add(approvals.Approval{Repo: "acme/app", PR: 42, SHA: "abc123", Agent: a, At: time.Now(), TokenNonce: "key1"})
	}
	var got []string
	app.mergepaceApprovalsOn(context.Background(), "acme/app", 42, "abc123", nil, everyoneWrites, nil, func(a approvals.Approval) bool {
		got = append(got, a.Agent)
		return false
	})
	if strings.Join(got, ",") != "r2" {
		t.Fatalf("after a name that claimed: %v", got)
	}
}

// On a GitHub App server, approvals through the server-wide access key are dropped
// before any lookup: however many there are, they take no maxSessionChecks
// place, and another reviewer after them still counts.
func TestMergepaceApprovalsSharedTokenTakesNoCheckOnApp(t *testing.T) {
	t.Parallel()

	_, app, _ := mergeSite(t)
	key := testAppKey(t)
	app.App = ghapp.New(99, key, app.GitHub.BaseURL)
	var looked []string
	app.AgentClaimed = func(_ context.Context, _, agent string) (bool, error) {
		looked = append(looked, agent)
		return false, nil
	}
	for i := range maxSessionChecks + 5 {
		app.Approvals.Add(approvals.Approval{Repo: "acme/app", PR: 42, SHA: "abc123", Agent: fmt.Sprintf("rev/s%d", i+1), At: time.Now(), TokenNonce: approvals.SharedToken, MakerID: 5})
	}
	app.Approvals.Add(approvals.Approval{Repo: "acme/app", PR: 42, SHA: "abc123", Agent: "octo/other", At: time.Now(), MakerID: 1})
	var got []string
	app.mergepaceApprovalsOn(context.Background(), "acme/app", 42, "abc123", nil, everyoneWrites, nil, func(a approvals.Approval) bool {
		got = append(got, a.Agent)
		return false
	})
	if strings.Join(got, ",") != "octo/other" || strings.Join(looked, ",") != "octo/other,other" {
		t.Fatalf("got %v, looked up %v; want only octo/other", got, looked)
	}
}

// A connector session (or an approval stored before #384 as owner/name
// through a key) counts only while its login has write access.
func TestConnectorSessionNeedsWrite(t *testing.T) {
	t.Parallel()

	_, app, _ := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	for i, a := range []string{"reader/reviewer", "octo/reviewer"} {
		app.Approvals.Add(approvals.Approval{Repo: "acme/app", PR: 42, SHA: "abc123", Agent: a, At: time.Now(), MakerID: int64(i + 1)})
	}
	writer := func(login string) (bool, error) { return login == "octo", nil }
	var got []string
	app.mergepaceApprovalsOn(context.Background(), "acme/app", 42, "abc123", nil, writer, nil, func(a approvals.Approval) bool {
		got = append(got, a.Agent)
		return false
	})
	if strings.Join(got, ",") != "octo/reviewer" {
		t.Fatalf("got %v", got)
	}
	// A failed check: the sessions already handed count, the rest don't.
	var asked []string
	broken := func(login string) (bool, error) {
		asked = append(asked, login)
		return false, errors.New("GitHub down")
	}
	got = nil
	app.mergepaceApprovalsOn(context.Background(), "acme/app", 42, "abc123", nil, broken, nil, func(a approvals.Approval) bool {
		got = append(got, a.Agent)
		return false
	})
	if len(got) != 0 || strings.Join(asked, ",") != "reader" {
		t.Fatalf("after a failed check: got %v, asked %v", got, asked)
	}
}

// Through the merge rules: a writer's connector session counts; once that
// login is read-only, it doesn't.
func TestConnectorSessionWriteAtMerge(t *testing.T) {
	t.Parallel()

	srv, app, h := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	p := mergerule.Policy{Default: mergerule.Outcome{Kind: mergerule.ReviewerAgent}}
	st := settings.From("acme/app", app.Settings.Base)
	st.Merge, st.UpdatedAt = &p, time.Now()
	if err := app.Settings.Set(st); err != nil {
		t.Fatal(err)
	}
	ask := func() map[string]any { app.forgetPR("acme/app", 42); _, out := canMerge(t, srv.URL, 42); return out }
	app.Approvals.Add(approvals.Approval{Repo: "acme/app", PR: 42, SHA: "abc123", Agent: "rev/reviewer", At: time.Now(), MakerID: 7})
	if out := ask(); out["allowed"] != true {
		t.Fatalf("writer's connector session: %v", out)
	}
	h.mu.Lock()
	h.perm = "read"
	h.mu.Unlock()
	if out := ask(); out["allowed"] != false {
		t.Fatalf("read-only login's session still counts: %v", out)
	}
}

// The server-wide access key and a token made without a maker have no owner to put in
// front of the name, so their approvals are stored under the bare name.
func TestApprovalsWithoutOwnerKeepTheBareName(t *testing.T) {
	t.Parallel()

	srv, app, _ := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	noMaker, _, _ := listed(t, app)(app.Tokens.Make("acme/app", "", time.Now()))
	for i, token := range []string{"tok", noMaker} {
		name := []string{"shared-rev", "nomaker-rev"}[i]
		body := `{"repo":"acme/app","pr":42,"agent":"` + name + `","head":"abc123"}`
		if code, out := post(t, srv.URL+"/api/v1/approve", token, body); code != http.StatusOK {
			t.Fatalf("%s: %d %v", name, code, out)
		}
	}
	var got []string
	for _, a := range app.Approvals.For("acme/app", 42, "abc123") {
		got = append(got, a.Agent)
	}
	sort.Strings(got)
	if strings.Join(got, ",") != "nomaker-rev,shared-rev" {
		t.Fatalf("stored names %v, want the bare names", got)
	}
}

// #594: a CI job's start key approves as its launcher (all its starts are
// one reviewer) without sign-in; with sign-in on, nobody's write access
// stands behind it yet, so it is refused with a message that says so.
func TestCIStartKeyApproval(t *testing.T) {
	t.Parallel()

	srv, app, _ := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	now := time.Now()
	r := agenttoken.Repo{Name: "acme/app", Host: "github.com", ID: "4242"}
	var keys []string
	for _, start := range []string{"s-00000000c1", "s-00000000c2"} {
		tok, c, err := app.Tokens.MakeCIStart(r, "l-ci1", start, agenttoken.RoleReviewer, "", now)
		if err != nil {
			t.Fatal(err)
		}
		if err := app.Issued.Add(c, now); err != nil {
			t.Fatal(err)
		}
		keys = append(keys, tok)
	}
	approve := func(tok, name string) (int, map[string]any) {
		return post(t, srv.URL+"/api/v1/approve", tok, `{"repo":"acme/app","pr":42,"agent":"`+name+`","head":"abc123"}`)
	}
	for i, tok := range keys {
		if code, out := approve(tok, fmt.Sprintf("rev%d", i)); code != http.StatusOK {
			t.Fatalf("CI key %d without sign-in: %d %v", i, code, out)
		}
	}
	got := app.Approvals.For("acme/app", 42, "abc123")
	if len(got) != 2 {
		t.Fatalf("approvals %+v", got)
	}
	// Both bound to the launcher, so they count as one reviewer.
	for _, a := range got {
		if a.TokenNonce != agenttoken.CIParentPrefix+"l-ci1" || a.MakerID != 0 {
			t.Fatalf("approval %+v, want it bound to the launcher", a)
		}
	}
	// Sign-in on: refused, and nothing stored.
	app.Approvals = &approvals.Store{}
	app.Auth = &auth.Sessions{}
	code, out := approve(keys[0], "rev0")
	msg, _ := out["error"].(string)
	if code != http.StatusForbidden || !strings.Contains(msg, "Approvals through a CI start key don't count yet with sign-in on") ||
		strings.Contains(msg, "made before approvals were tied") {
		t.Fatalf("CI key with sign-in on: %d %v", code, out)
	}
	if got := app.Approvals.For("acme/app", 42, "abc123"); len(got) != 0 {
		t.Fatalf("refused approval was stored: %+v", got)
	}
}

// A key that claimed a task in the repository can't approve there under
// another name, and its approvals stop counting once it claims (#520); a
// second key of the same person isn't blocked by the first key's claims.
// The claim's key comes from the claim itself (ClaimEvent), not the name.
func TestKeyThatClaimedCantApprove(t *testing.T) {
	t.Parallel()

	srv, app, _ := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.Router.Leases.OnEvent = app.ClaimEvent
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	now := time.Now()
	builder, bc, _ := listed(t, app)(app.Tokens.MakeBy("acme/app", "rev", 5, now))
	reviewer, rc, _ := listed(t, app)(app.Tokens.MakeBy("acme/app", "rev", 5, now))
	holdClaims(t, app, bc, rc)
	ask := func() map[string]any { app.forgetPR("acme/app", 42); _, out := canMerge(t, srv.URL, 42); return out }
	p := mergerule.Policy{Default: mergerule.Outcome{Kind: mergerule.ReviewerAgent}}
	st := settings.From("acme/app", app.Settings.Base)
	st.Merge, st.UpdatedAt = &p, now
	if err := app.Settings.Set(st); err != nil {
		t.Fatal(err)
	}
	approve := func(tok, agent string) (int, map[string]any) {
		return post(t, srv.URL+"/api/v1/approve", tok, `{"repo":"acme/app","pr":42,"agent":"`+agent+`","head":"abc123"}`)
	}

	// Before it claims anything, the builder key's approval counts.
	if code, out := approve(builder, "reviewer-1"); code != http.StatusOK {
		t.Fatalf("builder key before claiming: %d %v", code, out)
	}
	if out := ask(); out["allowed"] != true {
		t.Fatalf("after the builder key approved: %v", out)
	}
	// It claims a task under another name: the approval stops counting,
	// and it can't approve again under any name.
	code, out := post(t, srv.URL+"/api/v1/claim", builder, `{"repo":"acme/app","agent":"builder-1","task":"#6","paths":["api/**"]}`)
	if code != http.StatusOK {
		t.Fatalf("claim: %d %v", code, out)
	}
	if out := ask(); out["allowed"] != false {
		t.Fatalf("the builder key's approval still counts after it claimed: %v", out)
	}
	for _, name := range []string{"reviewer-1", "reviewer-2"} {
		if code, out := approve(builder, name); code != http.StatusConflict || !strings.Contains(out["error"].(string), "This key has claimed tasks") {
			t.Fatalf("builder key approving as %s: %d %v", name, code, out)
		}
	}
	// The claim's event carries the key, and the API's JSON doesn't show it.
	var held bool
	for _, e := range app.Events.Recent("acme/app", 10) {
		if e.Kind == events.ClaimGranted && e.Holder == bc.Nonce {
			held = true
		}
	}
	if !held {
		t.Fatalf("claim_granted without its key: %+v", app.Events.Recent("acme/app", 10))
	}
	if b, _ := json.Marshal(events.Event{Holder: bc.Nonce}); strings.Contains(string(b), bc.Nonce) {
		t.Fatalf("the key's nonce is in the JSON: %s", b)
	}
	// Released, the claim is still in the recent events: still refused.
	for _, l := range app.Router.Leases.Active("acme/app", time.Now()) {
		app.Router.Leases.Release(l.ID)
	}
	if code, out := approve(builder, "reviewer-3"); code != http.StatusConflict {
		t.Fatalf("builder key after releasing: %d %v", code, out)
	}
	// The same person's reviewer key isn't blocked by the builder key.
	if code, out := approve(reviewer, "reviewer-4"); code != http.StatusOK {
		t.Fatalf("the same person's reviewer key: %d %v", code, out)
	}
	if out := ask(); out["allowed"] != true {
		t.Fatalf("after the reviewer key approved: %v", out)
	}
}

// #762, end to end: a start key that claims a task through the API blocks
// its sibling starts (the same parent key) from approving in that
// repository, under any name, whether the claim is held now, in the recent
// events or only in the saved log, which is asked by the parent key. A
// worker key's starts all serve its one role, so its builder starts can't
// approve and its reviewer starts can't claim (roleAllows). A CI launcher
// has one role at a time too, but it can be switched from builder to
// reviewer, and all its starts, before and after, share one parent
// (ci:<launcher>): a builder start and a later reviewer start of it are the
// siblings here. Without sign-in, so CI approvals are taken.
func TestSiblingStartOfClaimingKeyCantApprove(t *testing.T) {
	t.Parallel()

	srv, app, _ := mergeSite(t)
	setModeForTest(t, app, "acme/app", settings.ModeFull) // not a new repository: it starts in Watch only (#1612)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	var saved bool // the saved log has the launcher's claim
	var asked []string
	app.KeyClaimed = func(_ context.Context, _, nonce string) (bool, error) {
		asked = append(asked, nonce)
		return saved && nonce == agenttoken.CIParentPrefix+"l-ci1", nil
	}
	app.Router.Leases.OnEvent = app.ClaimEvent
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	now := time.Now()
	r := agenttoken.Repo{Name: "acme/app", Host: "github.com", ID: "4242"}
	start := func(id, role string) string {
		tok, c, err := app.Tokens.MakeCIStart(r, "l-ci1", id, role, "", now)
		if err != nil {
			t.Fatal(err)
		}
		if err := app.Issued.Add(c, now); err != nil {
			t.Fatal(err)
		}
		return tok
	}
	builder, reviewer := start("s-00000000b1", agenttoken.RoleBuilder), start("s-00000000r1", agenttoken.RoleReviewer)
	approve := func(agent string) (int, string) {
		code, out := post(t, srv.URL+"/api/v1/approve", reviewer, `{"repo":"acme/app","pr":42,"agent":"`+agent+`","head":"abc123"}`)
		msg, _ := out["error"].(string)
		return code, msg
	}
	if code, out := post(t, srv.URL+"/api/v1/claim", builder, `{"repo":"acme/app","agent":"builder-s-00000000b1","task":"#9","paths":["x.go"]}`); code != http.StatusOK {
		t.Fatalf("claim: %d %v", code, out)
	}
	refused := func(when, agent string) {
		t.Helper()
		if code, msg := approve(agent); code != http.StatusConflict || !strings.Contains(msg, "This key has claimed tasks") || !strings.Contains(msg, "for a CI job") {
			t.Fatalf("sibling start approving as %s %s: %d %q", agent, when, code, msg)
		}
	}
	// Held now (and in the recent events), under any name.
	refused("while the claim is held", "reviewer-s-00000000r1")
	refused("while the claim is held", "someone-else")
	// Given back: still in the recent events.
	for _, l := range app.Router.Leases.Active("acme/app", time.Now()) {
		app.Router.Leases.Release(l.ID)
	}
	refused("after the claim was given back", "reviewer-s-00000000r1")
	// Only the saved log knows (after a restart): asked by the parent key.
	app.Events = &events.Log{}
	saved, asked = true, nil
	refused("after a restart", "reviewer-s-00000000r1")
	if len(asked) != 1 || asked[0] != agenttoken.CIParentPrefix+"l-ci1" {
		t.Fatalf("saved log asked for %v, want the launcher's key", asked)
	}
	if got := app.Approvals.For("acme/app", 42, "abc123"); len(got) != 0 {
		t.Fatalf("refused approvals were stored: %+v", got)
	}
}

// #762: without KeyClaimed (the saved log by key), an approval through a
// key fails closed: it isn't taken, and one already stored doesn't count,
// even though AgentClaimed answers.
func TestKeyClaimedMissingFailsClosed(t *testing.T) {
	t.Parallel()

	srv, app, _ := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.KeyClaimed = nil
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	tok, c, _ := listed(t, app)(app.Tokens.MakeBy("acme/app", "rev", 5, time.Now()))
	code, out := post(t, srv.URL+"/api/v1/approve", tok, `{"repo":"acme/app","pr":42,"agent":"reviewer","head":"abc123"}`)
	// #2181: Only another person is off here, so a person's approval on
	// GitHub helps too, and nothing says to turn it off.
	if msg, _ := out["error"].(string); code != http.StatusConflict || msg != errNoDatabaseOff.msg || strings.Contains(msg, "Only another person") {
		t.Fatalf("approve without KeyClaimed: %d %v", code, out)
	}
	if got := app.Approvals.For("acme/app", 42, "abc123"); len(got) != 0 {
		t.Fatalf("approval stored: %+v", got)
	}
	app.Approvals.Add(approvals.Approval{Repo: "acme/app", PR: 42, SHA: "abc123", Agent: "reviewer", At: time.Now(), TokenNonce: c.Nonce})
	var got []string
	app.mergepaceApprovalsOn(context.Background(), "acme/app", 42, "abc123", nil, everyoneWrites, nil, func(a approvals.Approval) bool {
		got = append(got, a.Agent)
		return false
	})
	if len(got) != 0 {
		t.Fatalf("approvals counted without KeyClaimed: %v", got)
	}
	// The server-wide access key is a key too (#1633): without the saved
	// log it can't approve either.
	if code, out := post(t, srv.URL+"/api/v1/approve", "tok", `{"repo":"acme/app","pr":42,"agent":"reviewer2","head":"abc123"}`); code != http.StatusConflict || out["error"] != errNoDatabaseOff.msg {
		t.Fatalf("server-wide access key without KeyClaimed: %d %v", code, out)
	}
}

// A key's claims are looked up in the saved event log too (KeyClaimed),
// by the nonce the approval is bound to; an unreadable log means the
// approval doesn't count (fail closed), never "no claims".
func TestKeyClaimedReadsTheSavedLog(t *testing.T) {
	t.Parallel()

	srv, app, _ := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	now := time.Now()
	tok, c, _ := listed(t, app)(app.Tokens.MakeBy("acme/app", "rev", 5, now))
	var asked []string
	var fail bool
	app.KeyClaimed = func(_ context.Context, repo, nonce string) (bool, error) {
		asked = append(asked, repo+" "+nonce)
		if fail {
			return false, errors.New("db down")
		}
		return nonce == c.Nonce, nil
	}
	code, out := post(t, srv.URL+"/api/v1/approve", tok, `{"repo":"acme/app","pr":42,"agent":"reviewer","head":"abc123"}`)
	if code != http.StatusConflict || !strings.Contains(out["error"].(string), "This key has claimed tasks") {
		t.Fatalf("key with a saved claim: %d %v", code, out)
	}
	if len(asked) != 1 || asked[0] != "acme/app "+c.Nonce {
		t.Fatalf("asked the log: %v", asked)
	}
	fail = true
	code, out = post(t, srv.URL+"/api/v1/approve", tok, `{"repo":"acme/app","pr":42,"agent":"reviewer","head":"abc123"}`)
	if code != http.StatusConflict || !strings.Contains(out["error"].(string), "need the server's database") {
		t.Fatalf("log unreadable: %d %v", code, out)
	}
	// The server-wide access key is looked up as "shared" (#1633): while
	// the log can't be read it can't approve, then it can.
	asked = nil
	if code, out := post(t, srv.URL+"/api/v1/approve", "tok", `{"repo":"acme/app","pr":42,"agent":"reviewer","head":"abc123"}`); code != http.StatusConflict || !strings.Contains(out["error"].(string), "need the server's database") {
		t.Fatalf("server-wide access key, log unreadable: %d %v", code, out)
	}
	fail = false
	if code, out := post(t, srv.URL+"/api/v1/approve", "tok", `{"repo":"acme/app","pr":42,"agent":"reviewer","head":"abc123"}`); code != http.StatusOK {
		t.Fatalf("server-wide access key: %d %v", code, out)
	}
	if len(asked) < 2 || slices.ContainsFunc(asked, func(a string) bool { return a != "acme/app shared" }) {
		t.Fatalf("looked up the server-wide access key: %v", asked)
	}
}

// A start key's claims count for its worker key, which is what approvals
// through its starts are bound to (tokenBinding); an access key counts by
// its own nonce; the server-wide access key and a connector account by
// their holder (#1633).
func TestHolderKey(t *testing.T) {
	t.Parallel()

	_, app, _ := mergeSite(t)
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	now := time.Now()
	_, w, _ := listed(t, app)(app.Tokens.MakeWorker([]string{"acme/app"}, agenttoken.RoleBuilder, "rev", 5, now))
	_, start, _ := app.Tokens.MakeStart(w, "acme/app", "s-1111", now)
	if err := app.Issued.Add(start, now); err != nil {
		t.Fatal(err)
	}
	_, access, _ := listed(t, app)(app.Tokens.MakeBy("acme/app", "rev", 5, now))
	for h, want := range map[string]string{
		"token:" + start.Nonce:  w.Nonce,
		"token:" + access.Nonce: access.Nonce,
		"token:":                "",
		"shared":                "shared",
		lease.AccountHolder(5):  "account:5",
		"account:0":             "",
		"account:x":             "",
		"":                      "",
	} {
		if got := app.holderKey(h); got != want {
			t.Errorf("holderKey(%q) = %q, want %q", h, got, want)
		}
	}
}
