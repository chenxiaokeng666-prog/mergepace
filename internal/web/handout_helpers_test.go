package web

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/dispatch"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/mergerule"
	"github.com/mergepace/mergepace/internal/oauth"
)

// handoutApp is a server with a reviewer start (s-00000000a1) and a builder
// start (s-00000000b1) in acme/app, and a clock the test moves.
func handoutApp(t *testing.T) (*Server, *time.Time) {
	t.Helper()
	app, _ := boardServer(t)
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { return now }
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil } // keys and connector accounts (#1633)
	app.Launch.Store = &fakeLaunchers{saved: map[string]launcher.Launcher{}, starts: []launcher.Start{
		{ID: "s-00000000a1", Repo: "acme/app", Role: launcher.RoleReviewer, Rule: "review", PR: 7, Head: "aaa", At: now.Add(-10 * time.Minute)},
		{ID: "s-00000000a2", Repo: "acme/app", Role: launcher.RoleReviewer, Rule: "review", PR: 9, Head: "ccc", At: now.Add(-10 * time.Minute)},
		{ID: "s-00000000b1", Repo: "acme/app", Role: launcher.RoleBuilder, Rule: "new_work", At: now.Add(-10 * time.Minute)},
	}}
	return app, &now
}

// waitingAnswer is a can_merge answer for a head waiting for a reviewer
// agent's approval.
func waitingAnswer(pr int, head string) mergeAnswer {
	return mergeAnswer{Repo: "acme/app", PR: pr, Head: head, CI: github.ChecksPassing,
		Decision: mergerule.Decision{Outcome: mergerule.Outcome{Kind: mergerule.ReviewerAgent}, Needs: "A reviewer agent approves (0 so far)."}}
}

func handouts(app *Server) []dispatch.Handout {
	return dispatch.LiveHandouts(app.Events.KeptLonger("acme/app"), app.Now())
}

func countKind(app *Server, kind string) int {
	n := 0
	for _, e := range app.Events.Recent("acme/app", events.KeepPerRepo) {
		if e.Kind == kind {
			n++
		}
	}
	return n
}

// ciStartKey is a CI job's start key (launcher l-ci1) for start id with
// role, held by app.
func ciStartKey(t *testing.T, app *Server, r agenttoken.Repo, id, role string) string {
	t.Helper()
	tok, c, err := app.Tokens.MakeCIStart(r, "l-ci1", id, role, "", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Issued.Add(c, time.Now()); err != nil {
		t.Fatal(err)
	}
	return tok
}

// groupStartKey is the start key of a reviewer worker key made by octo
// (account 1) in setup group group, both held by app.
func groupStartKey(t *testing.T, app *Server, r agenttoken.Repo, group string) string {
	t.Helper()
	now := time.Now()
	_, w, err := listed(t, app)(app.Tokens.MakeWorkerInGroup([]agenttoken.Repo{r}, agenttoken.RoleReviewer, "octo", 1, group, now))
	if err != nil {
		t.Fatal(err)
	}
	tok, c, err := listed(t, app)(app.Tokens.MakeStart(w, "acme/app", "s-00000000d1", now))
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []agenttoken.Claims{w, c} {
		if err := app.Issued.Add(k, now); err != nil {
			t.Fatal(err)
		}
	}
	return tok
}

// handOutAs is app.handOut, signed in through the connector as agent's
// login (login/name) when connector is true and ctx has no sign-in yet:
// a connector hand-out needs the account ID (reviewerRun). Each login has
// its own account ID.
func handOutAs(ctx context.Context, app *Server, agent string, connector bool, ans mergeAnswer) *reviewHandout {
	if connector && mcpUser(ctx) == nil {
		login, _, _ := strings.Cut(agent, "/")
		ctx = context.WithValue(ctx, mcpUserKey{}, &oauth.User{Login: login, ID: accountIDOf(login)})
	}
	return app.handOut(ctx, agent, connector, ans)
}

// handOut (tests only: production code always passes bind to handOutIf,
// so no head is handed out without a binding) hands ans's head to agent when agent is a reviewer run and the
// head waits for a reviewer agent, and says whether the head is its or
// another run's. connector is true for a call through the connector (MCP),
// whose session counts as a reviewer under a reviewer start's name when it
// never claimed a task in the repository; the caller checks it has write access first, as a hand-out
// changes who reviews. nil means no hand-out applies: the caller isn't a
// reviewer run (a builder, a run with no name), it already gave a verdict on
// this head, or the head doesn't wait for a reviewer (reviewWaits: changes
// asked on it count as not waiting).
func (s *Server) handOut(ctx context.Context, agent string, connector bool, ans mergeAnswer) *reviewHandout {
	return s.handOutIf(ctx, agent, connector, ans, false, nil)
}

// handOutWithKey is handOut through the API with an access key of login's
// (accountIDOf), as handOutBinding binds a key its maker made.
func handOutWithKey(app *Server, login, agent string, ans mergeAnswer) *reviewHandout {
	b := binding{nonce: "key-" + login, maker: accountIDOf(login), login: login}
	return app.handOutIf(context.Background(), agent, false, ans, false, func() (binding, bool) { return b, true })
}

// handOutWithStartKey is handOut through the API with the start key of the
// start agent's name ends with: bound to that start (#2145), under the
// worker key "worker-of-<start ID>" (its nonce, as keyBinding binds it).
func handOutWithStartKey(app *Server, agent string, ans mergeAnswer) *reviewHandout {
	_, id, _ := launcher.StartIDFromAgent(agent)
	b := binding{nonce: "worker-of-" + id, start: id}
	return app.handOutIf(context.Background(), agent, false, ans, false, func() (binding, bool) { return b, true })
}

// accountIDOf is a test login's GitHub account ID: octo is 1, as in the
// claim events the tests add.
func accountIDOf(login string) int64 {
	if strings.EqualFold(login, "octo") {
		return 1
	}
	var id uint64 = 100
	for _, c := range strings.ToLower(login) {
		id = id*31 + uint64(c)
	}
	// Kept positive and never octo's 1, however long the login: 0 or a
	// negative ID counts as no account ID.
	return int64(id%(1<<62)) + 2
}

// endingLaunchers is fakeLaunchers whose MarkStartEnded fails when fail
// is set, as a database that is down.
type endingLaunchers struct {
	*fakeLaunchers
	fail bool
}

func (f endingLaunchers) MarkStartEnded(ctx context.Context, repo, startID string, at time.Time) (bool, error) {
	if f.fail {
		return false, errors.New("database down")
	}
	return f.fakeLaunchers.MarkStartEnded(ctx, repo, startID, at)
}

// ctxStarts is fakeLaunchers keeping the context MarkStartEnded was called
// with.
type ctxStarts struct {
	*fakeLaunchers
	mu  sync.Mutex
	got context.Context
	err error // got's Err when it was called
}

func (c *ctxStarts) MarkStartEnded(ctx context.Context, repo, startID string, at time.Time) (bool, error) {
	c.mu.Lock()
	c.got, c.err = ctx, ctx.Err()
	c.mu.Unlock()
	return c.fakeLaunchers.MarkStartEnded(ctx, repo, startID, at)
}

// reviewsOf is evs as reviewersCount reads its reviews.
func reviewsOf(evs []events.Event) func() []events.Event {
	return func() []events.Event { return evs }
}

// keptReviewsOn is login's kept reviews on pull request pr, as
// reviewerWritesOn takes them.
func keptReviewsOn(app *Server, login string, pr int) []reviewOn {
	return reviewsBy(app.Events.KeptLonger("acme/app"))[reviewKey(login, pr)]
}
