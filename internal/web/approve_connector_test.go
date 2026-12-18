package web

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/approvals"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/lease"
	"github.com/mergepace/mergepace/internal/oauth"
	"github.com/mergepace/mergepace/internal/settings"
)

// connectorCtx is a connector call's context, signed in as login with
// GitHub account ID id.
func connectorCtx(login string, id int64) context.Context {
	return context.WithValue(context.Background(), mcpUserKey{}, &oauth.User{Login: login, ID: id})
}

// #1633: a builder's connector session that picks a new name can't approve
// its own pull request: the account that claimed a task can't approve
// through the connector under any name, and an approval it already saved
// doesn't count. Another account can, and the claim event records the
// account as holder.
func TestConnectorAccountThatClaimedCantApprove(t *testing.T) {
	t.Parallel()

	_, app, _ := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	var asked []string
	app.KeyClaimed = func(_ context.Context, _, key string) (bool, error) {
		asked = append(asked, key)
		return false, nil
	}
	ctx := connectorCtx("octo", 1)
	// Saved before the claim: it stops counting once the account claims.
	if _, err := app.approve(ctx, "acme/app", 42, "octo/early", "abc123"); err != nil {
		t.Fatalf("an account that never claimed: %v", err)
	}
	counted := func() []string {
		var got []string
		app.mergepaceApprovalsOn(context.Background(), "acme/app", 42, "abc123", nil, everyoneWrites, nil, func(a approvals.Approval) bool {
			got = append(got, a.Agent)
			return false
		})
		return got
	}
	if got := counted(); strings.Join(got, ",") != "octo/early" {
		t.Fatalf("before the claim: %v", got)
	}
	if !slices.Contains(asked, "account:1") {
		t.Fatalf("the account's claims weren't looked up: %v", asked)
	}
	l, err := app.Router.Leases.GrantBy("acme/app", "octo/builder-1", lease.AccountHolder(1), "#5", []string{"web/**"}, time.Hour, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	app.ClaimEvent("granted", l)
	var granted events.Event
	for _, e := range app.Events.Recent("acme/app", 10) {
		if e.Kind == events.ClaimGranted {
			granted = e
		}
	}
	if granted.Holder != "account:1" || granted.MakerID != 1 {
		t.Fatalf("claim event: holder %q, maker %d; want account:1, 1", granted.Holder, granted.MakerID)
	}
	_, err = app.approve(ctx, "acme/app", 42, "octo/fresh-name", "abc123")
	if err == nil || err.Error() != errAccountClaimed.Error() {
		t.Fatalf("approving under a fresh name after a claim: %v", err)
	}
	if got := counted(); len(got) != 0 {
		t.Fatalf("an approval of the account that claimed counted: %v", got)
	}
	// Given back, the claim still counts: from the event.
	app.Router.Leases.Release(l.ID)
	if _, err := app.approve(ctx, "acme/app", 42, "octo/fresh-name", "abc123"); err == nil {
		t.Fatal("approved after the claim was given back")
	}
	// Another account's session can.
	if _, err := app.approve(connectorCtx("lead", 9), "acme/app", 42, "lead/reviewer", "abc123"); err != nil {
		t.Fatalf("another account: %v", err)
	}
	if got := counted(); strings.Join(got, ",") != "lead/reviewer" {
		t.Fatalf("after another account approved: %v", got)
	}
	// A sign-in with no account ID can't approve at all.
	if _, err := app.approve(connectorCtx("old", 0), "acme/app", 42, "old/reviewer", "abc123"); err == nil || err.Error() != approveSignInAgain {
		t.Fatalf("a sign-in without an account ID: %v", err)
	}
	// Nor a connector approval saved without one.
	app.Approvals.Add(approvals.Approval{Repo: "acme/app", PR: 42, SHA: "abc123", Agent: "nobody/reviewer", At: time.Now()})
	if got := counted(); strings.Join(got, ",") != "lead/reviewer" {
		t.Fatalf("a connector approval without an account counted: %v", got)
	}
}

// #1633: claims saved before connector and server-wide key claims recorded
// their holder (holder "", by maker) still count: an account's old claim
// refuses its connector approvals, an old claim with no maker refuses the
// server-wide access key's. While the saved log can't be read, neither can
// approve, and their saved approvals don't count.
func TestOldClaimsAndUnreadableHistoryRefuse(t *testing.T) {
	t.Parallel()

	srv, app, _ := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	var down bool
	app.KeyClaimed = func(context.Context, string, string) (bool, error) {
		if down {
			return false, errors.New("db down")
		}
		return false, nil
	}
	shared := func(agent string) (int, map[string]any) {
		return post(t, srv.URL+"/api/v1/approve", "tok", `{"repo":"acme/app","pr":42,"agent":"`+agent+`","head":"abc123"}`)
	}
	// Approved before anything claimed, then the log goes down.
	if _, err := app.approve(connectorCtx("octo", 1), "acme/app", 42, "octo/reviewer", "abc123"); err != nil {
		t.Fatal(err)
	}
	if code, out := shared("ci-reviewer"); code != http.StatusOK {
		t.Fatalf("server-wide access key: %d %v", code, out)
	}
	down = true
	var got []string
	app.mergepaceApprovalsOn(context.Background(), "acme/app", 42, "abc123", nil, everyoneWrites, nil, func(a approvals.Approval) bool {
		got = append(got, a.Agent)
		return false
	})
	if len(got) != 0 {
		t.Fatalf("counted while the saved log can't be read: %v", got)
	}
	if _, err := app.approve(connectorCtx("octo", 1), "acme/app", 42, "octo/reviewer-2", "abc123"); err != errNoHistory {
		t.Fatalf("connector approval while the saved log can't be read: %v", err)
	}
	if code, out := shared("ci-reviewer-2"); code != http.StatusConflict || !strings.Contains(out["error"].(string), "need the server's database") {
		t.Fatalf("server-wide access key while the saved log can't be read: %d %v", code, out)
	}
	down = false
	now := time.Now()
	app.Events.Add(events.Event{At: now, Repo: "acme/app", Kind: events.ClaimGranted, Agent: "octo/builder", Task: "#5", MakerID: 1})
	if _, err := app.approve(connectorCtx("octo", 1), "acme/app", 42, "octo/reviewer-3", "abc123"); err == nil || err.Error() != errAccountClaimed.Error() {
		t.Fatalf("connector approval after an old claim of the account: %v", err)
	}
	if code, out := shared("ci-reviewer-3"); code != http.StatusOK {
		t.Fatalf("server-wide access key, the old claim has a maker: %d %v", code, out)
	}
	app.Events.Add(events.Event{At: now, Repo: "acme/app", Kind: events.ClaimGranted, Agent: "builder", Task: "#6"})
	if code, out := shared("ci-reviewer-4"); code != http.StatusConflict || !strings.Contains(out["error"].(string), "This key has claimed tasks") {
		t.Fatalf("server-wide access key after an old claim with no maker: %d %v", code, out)
	}
}

// #1633: the server-wide access key that claimed a task can't approve,
// under any name: its claim event records "shared" as holder.
func TestSharedKeyClaimRefuses(t *testing.T) {
	t.Parallel()

	srv, app, _ := mergeSite(t)
	setModeForTest(t, app, "acme/app", settings.ModeFull) // not a new repository: it starts in Watch only (#1612)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.Router.Leases.OnEvent = app.ClaimEvent // as the server wires it
	if code, out := post(t, srv.URL+"/api/v1/claim", "tok", `{"repo":"acme/app","agent":"builder-1","task":"#5","paths":["api/**"]}`); code != http.StatusOK {
		t.Fatalf("claim: %d %v", code, out)
	}
	var granted events.Event
	for _, e := range app.Events.Recent("acme/app", 10) {
		if e.Kind == events.ClaimGranted {
			granted = e
		}
	}
	if granted.Holder != approvals.SharedToken {
		t.Fatalf("claim event holder %q, want shared", granted.Holder)
	}
	code, out := post(t, srv.URL+"/api/v1/approve", "tok", `{"repo":"acme/app","pr":42,"agent":"fresh-name","head":"abc123"}`)
	if code != http.StatusConflict || !strings.Contains(out["error"].(string), "This key has claimed tasks") {
		t.Fatalf("server-wide access key after its claim: %d %v", code, out)
	}
}

// #1633: a connector approval saved before approvals were bound to the
// account (MakerID 0) doesn't count, and doesn't block the same session
// approving the commit again: the new approval, with the account, replaces
// it and counts.
func TestOldConnectorApprovalReplacedOnReapproval(t *testing.T) {
	t.Parallel()

	_, app, _ := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.Approvals.Add(approvals.Approval{Repo: "acme/app", PR: 42, SHA: "abc123", Agent: "rev/r1", Base: "main", At: time.Now()})
	counted := func() []string {
		var got []string
		app.mergepaceApprovalsOn(context.Background(), "acme/app", 42, "abc123", nil, everyoneWrites, nil, func(a approvals.Approval) bool {
			got = append(got, a.Agent)
			return false
		})
		return got
	}
	if got := counted(); len(got) != 0 {
		t.Fatalf("an old connector approval counted: %v", got)
	}
	if _, err := app.approve(connectorCtx("rev", 7), "acme/app", 42, "rev/r1", "abc123"); err != nil {
		t.Fatalf("approving again: %v", err)
	}
	got := app.Approvals.For("acme/app", 42, "abc123")
	if len(got) != 1 || got[0].MakerID != 7 {
		t.Fatalf("saved approvals: %+v, want one with the account", got)
	}
	if got := counted(); strings.Join(got, ",") != "rev/r1" {
		t.Fatalf("after approving again: %v", got)
	}
}

// #1836: approve_pr refuses when the pull request's base branch changed
// at or after the reviewer's start was made (or its first hand-out by start
// ID, if earlier), and when the timeline can't be read. With no start
// known, any change refuses: a hand-out by name or the head's push doesn't
// tell when it read the pull request (#2042). With no base change since,
// the approval counts.
func TestApproveRefusedAfterBaseChange(t *testing.T) {
	t.Parallel()

	handed := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	at := func(d time.Duration) string {
		return `[{"event":"base_ref_changed","created_at":"` + handed.Add(d).Format(time.RFC3339) + `"}]`
	}
	handOut := func(agent, detail string, d time.Duration) events.Event {
		return events.Event{At: handed.Add(d), Repo: "acme/app", Kind: events.ReviewHandedOut, PR: 42, Agent: agent, Detail: detail}
	}
	// Every page full: longer than PullBaseChanges reads.
	tooLong := "[" + strings.TrimSuffix(strings.Repeat(`{"event":"commented"},`, 100), ",") + "]"
	const refused = "Pull request #42 now merges into main, not the branch you reviewed it against. Review it again against main, then approve it."
	const unknown = "Pull request #42's base branch changed to main, and Mergepace can't tell whether you reviewed it before or after that. Review it again against main, then approve it."
	// filler: kept-longer events for another pull request, 4 hours after
	// handed, enough to push everything older out of KeptLonger.
	var filler []events.Event
	for i := range events.KeepLongerPerRepo + 60 {
		filler = append(filler, events.Event{At: handed.Add(4*time.Hour + time.Duration(i)*time.Second), Repo: "acme/app", Kind: events.Review, PR: 99, Detail: "x"})
	}
	cases := []struct {
		name     string
		agent    string
		timeline string
		// handOut: the head handed to this agent at handed ("" none);
		// pushed: the head's push recorded at handed; start: a reviewer
		// start for #42 made at handed (Launch.Store).
		handOut       string
		pushed, start bool
		// otherStart: also a reviewer start s-00000000c1 for #50, made
		// when the starts were.
		otherStart bool
		// startAt: when that start was made, after handed; more: other
		// events recorded too.
		startAt time.Duration
		more    []events.Event
		// owner: whose run start is (its MCPLogin): "" rev (the
		// approving account, 7), "lead" another account, "-" nobody
		// known (its launcher is gone).
		owner string
		want  string // "" approved, else part of the refusal
	}{
		{name: "no base change", agent: "rev/r1", want: ""},
		{name: "no base change since the hand-out", agent: "rev/r1", handOut: "rev/r1", want: ""},
		{name: "no start ID: a hand-out by name doesn't tell", agent: "rev/r1", handOut: "rev/r1", timeline: at(-time.Minute), want: unknown},
		{name: "no start ID: a same-named run's hand-out doesn't tell", agent: "rev/r1", handOut: "rev/r1", timeline: at(time.Minute),
			more: []events.Event{handOut("rev/r1", "abc123 -", 30*time.Minute)}, want: unknown},
		{name: "no start ID: a bare name's hand-out doesn't tell", agent: "rev/r1", handOut: "r1", timeline: at(-time.Minute), want: unknown},
		{name: "no start ID: the head's push doesn't tell (its webhook can be late)", agent: "rev/r1", pushed: true, timeline: at(-time.Minute), want: unknown},
		{name: "timeline can't be read", agent: "rev/r1", handOut: "rev/r1", timeline: "500", want: "can't read whether pull request #42's base branch changed"},
		{name: "nothing known: any change refuses", agent: "rev/r1", timeline: at(-time.Hour), want: unknown},
		{name: "start not found: any change refuses", agent: "rev-s-00000000ff", start: true, timeline: at(-time.Hour), want: unknown},
		{name: "start for the pull request: changed before it", agent: "rev-s-00000000a1", start: true, timeline: at(-time.Minute), want: ""},
		{name: "start for the pull request: changed after it", agent: "rev-s-00000000a1", start: true, timeline: at(time.Minute), want: refused},
		{name: "start for the pull request: changed in its second", agent: "rev-s-00000000a1", start: true, timeline: at(0), want: refused},
		{name: "start made before its hand-out: the start counts", agent: "rev-s-00000000a1", start: true, timeline: at(10 * time.Minute),
			more: []events.Event{handOut("rev-s-00000000a1", "abc123 s-00000000a1", 35*time.Minute)}, want: refused},
		{name: "first hand-out pushed out: the start still counts", agent: "rev-s-00000000a1", start: true, timeline: at(10 * time.Minute),
			more: append([]events.Event{handOut("rev-s-00000000a1", "abc123 s-00000000a1", 0)}, append(filler, handOut("rev-s-00000000a1", "abc123 s-00000000a1", 5*time.Hour))...), want: refused},
		{name: "hand-out by start ID before the start's time", agent: "rev-s-00000000a1", start: true, startAt: time.Hour, timeline: at(time.Minute),
			more: []events.Event{handOut("rev-s-00000000a1", "abc123 s-00000000a1", 0)}, want: refused},
		{name: "hand-out by start ID to another name with it", agent: "reviewer-2-s-00000000a1", start: true, startAt: time.Hour, timeline: at(time.Minute),
			more: []events.Event{handOut("reviewer-s-00000000a1", "abc123 s-00000000a1", 0)}, want: refused},
		{name: "hand-out by start ID: changed before it", agent: "reviewer-2-s-00000000a1", start: true, startAt: time.Hour, timeline: at(-time.Minute),
			more: []events.Event{handOut("reviewer-s-00000000a1", "abc123 s-00000000a1", 0)}, want: ""},
		{name: "start for another pull request: changed before it", agent: "rev-s-00000000c1", otherStart: true, timeline: at(-time.Minute), want: unknown},
		{name: "start for another pull request: changed after it", agent: "rev-s-00000000c1", otherStart: true, timeline: at(time.Minute), want: unknown},
		{name: "start for another pull request: its hand-out of this one doesn't tell", agent: "rev-s-00000000c1", otherStart: true, startAt: time.Hour, timeline: at(time.Minute),
			more: []events.Event{handOut("rev-s-00000000c1", "abc123 s-00000000c1", 0)}, want: unknown},
		{name: "a name borrowing another run's newer start", agent: "rev/r1-s-00000000c1", otherStart: true, startAt: time.Hour, timeline: at(time.Minute),
			handOut: "rev/r1", want: unknown},
		// #2067: a start of this pull request counts only for the run it
		// was made for, not for a name that carries its ID.
		// #2146: refused for the borrowed name before the base is checked,
		// so no base-change refusal is recorded under it.
		{name: "a name carrying another account's newer start for the pull request", agent: "rev/r1-s-00000000a1", start: true, owner: "lead", startAt: time.Hour,
			timeline: at(time.Minute), handOut: "rev/r1", want: "the ID of a start Mergepace made for another account's run"},
		{name: "the run that newer start was made for still counts", agent: "lead-s-00000000a1", start: true, startAt: time.Hour, timeline: at(time.Minute), want: ""},
		{name: "a start whose owner can't be read", agent: "rev-s-00000000a1", start: true, owner: "-", startAt: time.Hour, timeline: at(time.Minute), want: unknown},
		{name: "a few seconds before the start counts as after", agent: "rev-s-00000000a1", start: true, timeline: at(-3 * time.Second), want: refused},
		{name: "timeline too long", agent: "rev/r1", handOut: "rev/r1", timeline: tooLong, want: "no new approval can count, from an agent or on GitHub. Open a new pull request for this change, or have someone who can bypass the branch's rules merge it by hand."},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			_, app, h := mergeSite(t)
			app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
			app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
			h.timeline = c.timeline
			if c.handOut != "" {
				app.Events.Add(events.Event{At: handed, Repo: "acme/app", Kind: events.ReviewHandedOut, PR: 42, Agent: c.handOut, Detail: "abc123 -"})
			}
			if c.pushed {
				app.Events.Add(events.Event{At: handed, Repo: "acme/app", Kind: events.PRPushed, PR: 42, Detail: "abc123"})
			}
			if c.start {
				st := launcher.Start{ID: "s-00000000a1", Repo: "acme/app", LauncherID: "l-1", Role: launcher.RoleReviewer, Rule: "review", PR: 42, Head: "abc123",
					At: handed.Add(c.startAt), Result: launcher.ResultSent, MCPLogin: "rev", MCPID: 7}
				switch c.owner {
				case "lead":
					st.MCPLogin, st.MCPID = "lead", 9
				case "-":
					st.MCPLogin, st.MCPID = "", 0
				}
				app.Launch.Store = withLauncherL1(newStartsDB(st))
			}
			if c.otherStart {
				made := handed.Add(c.startAt)
				app.Launch.Store = withLauncherL1(newStartsDB(launcher.Start{ID: "s-00000000c1", Repo: "acme/app", LauncherID: "l-1", Role: launcher.RoleReviewer, Rule: "review", PR: 50, Head: "def456", At: made, Result: launcher.ResultSent}))
			}
			for _, e := range c.more {
				app.Events.Add(e)
			}
			_, err := app.approve(connectorCtx("rev", 7), "acme/app", 42, c.agent, "abc123")
			got := app.Approvals.For("acme/app", 42, "abc123")
			if c.want == "" {
				if err != nil || len(got) != 1 {
					t.Fatalf("approve: %v, saved %+v; want it taken", err, got)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("approve: %v, want a refusal with %q", err, c.want)
			}
			if len(got) != 0 {
				t.Fatalf("saved %+v after a refusal", got)
			}
			// A base-change refusal is recorded only when the base refused.
			based := c.want == refused || c.want == unknown
			for _, e := range app.Events.KeptLonger("acme/app") {
				if e.Kind == events.ApproveRefused && strings.HasPrefix(e.Detail, baseRefusedPrefix) && !based {
					t.Fatalf("recorded a base-change refusal %+v for a refusal of another kind", e)
				}
			}
		})
	}
}

// #1836: the refusal after a base change asks the reviewer to review the
// pull request again against the new base and approve it: that approval
// counts when the base hasn't changed since the refusal, for that run only,
// and a change after the refusal refuses again.
func TestApproveAgainAfterBaseChangeRefused(t *testing.T) {
	t.Parallel()

	changed := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	timeline := func(ts ...time.Time) string {
		var parts []string
		for _, at := range ts {
			parts = append(parts, `{"event":"base_ref_changed","created_at":"`+at.Format(time.RFC3339)+`"}`)
		}
		return "[" + strings.Join(parts, ",") + "]"
	}
	for _, agent := range []string{"rev/r1", "rev-s-00000000a1"} {
		t.Run(agent, func(t *testing.T) {
			t.Parallel()
			_, app, h := mergeSite(t)
			app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
			app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
			now := changed.Add(time.Minute)
			app.Now = func() time.Time { return now }
			setTimeline := func(s string) {
				h.mu.Lock()
				h.timeline = s
				h.mu.Unlock()
			}
			approve := func(name string) error {
				_, err := app.approve(connectorCtx("rev", 7), "acme/app", 42, name, "abc123")
				return err
			}
			// Nothing known about when it read the pull request: refused.
			setTimeline(timeline(changed))
			if err := approve(agent); err == nil || !strings.Contains(err.Error(), "Review it again against main") {
				t.Fatalf("first approval: %v, want refused", err)
			}
			// Another run wasn't told: still refused.
			if err := approve("rev/r9"); err == nil || !strings.Contains(err.Error(), "Review it again against main") {
				t.Fatalf("another run's approval: %v, want refused", err)
			}
			// Changed again after the refusal: refused again.
			now = now.Add(time.Minute)
			setTimeline(timeline(changed, changed.Add(time.Minute+30*time.Second)))
			if err := approve(agent); err == nil || !strings.Contains(err.Error(), "Review it again against main") {
				t.Fatalf("approval after a change since the refusal: %v, want refused", err)
			}
			if got := app.Approvals.For("acme/app", 42, "abc123"); len(got) != 0 {
				t.Fatalf("saved %+v after refusals", got)
			}
			// Reviewed again, no change since this refusal: taken.
			now = now.Add(time.Minute)
			if err := approve(agent); err != nil {
				t.Fatalf("approval after the refusal: %v, want it taken", err)
			}
			if got := app.Approvals.For("acme/app", 42, "abc123"); len(got) != 1 {
				t.Fatalf("saved %+v, want the approval", got)
			}
		})
	}
}

// #1836: a first approval within baseChangeSkew after the base change is
// refused, and the approval after it is taken, however much later: the
// changes the refusal named are covered by GitHub's time, not this
// server's, so the skew margin can't lock the run out.
func TestApproveAgainAfterBaseChangeRefusedInsideSkew(t *testing.T) {
	t.Parallel()

	changed := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	for _, later := range []time.Duration{time.Second, time.Hour, 24 * time.Hour} {
		t.Run(later.String(), func(t *testing.T) {
			t.Parallel()
			_, app, h := mergeSite(t)
			app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
			app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
			now := changed.Add(2 * time.Second)
			app.Now = func() time.Time { return now }
			h.mu.Lock()
			h.timeline = `[{"event":"base_ref_changed","created_at":"` + changed.Format(time.RFC3339) + `"}]`
			h.mu.Unlock()
			approve := func() error {
				_, err := app.approve(connectorCtx("rev", 7), "acme/app", 42, "rev/r1", "abc123")
				return err
			}
			if err := approve(); err == nil || !strings.Contains(err.Error(), "Review it again against main") {
				t.Fatalf("first approval: %v, want refused", err)
			}
			now = now.Add(later)
			if err := approve(); err != nil {
				t.Fatalf("approval %s after the refusal: %v, want it taken", later, err)
			}
			if got := app.Approvals.For("acme/app", 42, "abc123"); len(got) != 1 {
				t.Fatalf("saved %+v, want the approval", got)
			}
		})
	}
}
