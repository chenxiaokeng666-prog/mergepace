package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/approvals"
	"github.com/mergepace/mergepace/internal/auth"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/lease"
	"github.com/mergepace/mergepace/internal/mergerule"
	"github.com/mergepace/mergepace/internal/settings"
)

// reviewerKeySite is mergeSite with one routine for every role (launcher
// l-1, builders and reviewers, run as octo, account 1, added by addedBy),
// a builder start s-00000000b1 called in as octo, a reviewer start
// s-00000000a1 for pull request 42 whose call-in isn't saved yet (the
// background write hasn't run), and octo's builder run holding a claim
// through the connector (#2375).
func reviewerKeySite(t *testing.T, addedBy string, addedByID int64) (*httptest.Server, *Server, *startsDB) {
	t.Helper()
	srv, app, _ := mergeSite(t)
	return srv, app, withReviewerKey(t, app, addedBy, addedByID)
}

// withReviewerKey sets app up as reviewerKeySite does.
func withReviewerKey(t *testing.T, app *Server, addedBy string, addedByID int64) *startsDB {
	t.Helper()
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	app.CILogins = &fakeCIStore{used: map[string]bool{}}
	made := time.Now().Add(-time.Minute)
	db := newStartsDB(
		launcher.Start{ID: "s-00000000b1", Repo: "acme/app", LauncherID: "l-1", Role: launcher.RoleBuilder, Rule: "new_work", Task: "#5", At: made, Result: launcher.ResultSent, MCPLogin: "octo", MCPID: 1},
		launcher.Start{ID: "s-00000000a1", Repo: "acme/app", LauncherID: "l-1", Role: launcher.RoleReviewer, Rule: "review", PR: 42, Head: "abc123", At: made, Result: launcher.ResultSent},
	)
	db.saved["l-1"] = launcher.Launcher{ID: "l-1", Repo: "acme/app", Host: "github.com", RepoID: "4242", Kind: "claude_code_task",
		Role: launcher.RoleBuilder, Roles: []launcher.Role{launcher.RoleBuilder, launcher.RoleReviewer},
		RunsAs: "octo", RunsAsID: 1, CreatedBy: addedBy, CreatedByID: addedByID}
	app.Launch.Store = db
	l, err := app.Router.Leases.GrantBy("acme/app", "octo/builder-s-00000000b1", lease.AccountHolder(1), "#5", []string{"web/**"}, time.Hour, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	app.ClaimEvent("granted", l)
	return db
}

// startInfoAs is start_info through the connector for octo's start id.
func startInfoAs(t *testing.T, app *Server, id string) startInfoAnswer {
	t.Helper()
	st, ok, err := app.readStart(context.Background(), "acme/app", id)
	if err != nil || !ok {
		t.Fatalf("start %s: %v %v", id, ok, err)
	}
	ans, err := app.startInfo(connectorCtx("octo", 1), st, lease.AccountHolder(1), "octo")
	if err != nil {
		t.Fatalf("start_info %s: %v", id, err)
	}
	return ans
}

// approveWithKey is approve_pr's checks and approval for a connector
// session of octo sent with key, of pull request 42's head abc123.
func (s *Server) approveWithKey(ctx context.Context, agent, key string) (approvals.Approval, error) {
	if err := s.mcpRoleCheck(ctx, "acme/app", agent, useApprove); err != nil {
		return approvals.Approval{}, err
	}
	b, name, err := s.mcpApprovalKey(ctx, "acme/app", agent, key)
	if err != nil {
		return approvals.Approval{}, err
	}
	return s.approveBound(ctx, "acme/app", 42, name, "abc123", b)
}

// #2375: one routine for every role, on one account whose builders claim
// tasks. Its reviewer start gets an approval key from start_info (once,
// outside the role text), and an approval with it counts where the
// connector's own is refused. A builder start gets no key.
func TestReviewerStartApprovalKeyCounts(t *testing.T) {
	t.Parallel()

	srv, app, _ := reviewerKeySite(t, "octo", 1)
	octo := connectorCtx("octo", 1)
	if ans := startInfoAs(t, app, "s-00000000b1"); ans.ApprovalKey != "" {
		t.Fatal("a builder start got an approval key")
	}
	ans := startInfoAs(t, app, "s-00000000a1")
	key := ans.ApprovalKey
	if !strings.HasPrefix(key, agenttoken.Prefix) {
		t.Fatalf("no approval key for the reviewer start: %+v", ans)
	}
	if strings.Contains(ans.RoleText, key) {
		t.Fatal("the approval key is in the role text")
	}
	if again := startInfoAs(t, app, "s-00000000a1"); again.ApprovalKey != "" {
		t.Fatal("start_info gave a second approval key for one start")
	}
	// Through the API, a start's answer never carries one.
	if ans2, err := app.startInfo(context.Background(), launcher.Start{ID: "s-00000000a1", Repo: "acme/app", LauncherID: "l-1", Role: launcher.RoleReviewer, At: time.Now(), Result: launcher.ResultSent}, lease.AccountHolder(1), ""); err != nil || ans2.ApprovalKey != "" {
		t.Fatalf("through the API: %v, key given %v", err, ans2.ApprovalKey != "")
	}

	// The connector's own approval is refused: the account claimed.
	if _, err := app.approveAs(octo, "octo/rev-s-00000000a1"); err == nil || err.Error() != errAccountClaimed.Error() {
		t.Fatalf("connector approval of an account that claimed: %v", err)
	}
	// The hand-out goes by the key too.
	ma, err := app.decideMerge(context.Background(), "acme/app", 42)
	if err != nil {
		t.Fatal(err)
	}
	if h := app.handOutIf(octo, "octo/rev-s-00000000a1", false, ma, false, func() (binding, bool) {
		b, _, err := app.mcpApprovalKey(octo, "acme/app", "octo/rev-s-00000000a1", key)
		return b, err == nil
	}); h == nil || h.Status != handoutYours {
		t.Fatalf("hand-out with the key: %+v", h)
	}
	a, err := app.approveWithKey(octo, "octo/rev-s-00000000a1", key)
	if err != nil {
		t.Fatalf("approval with the key: %v", err)
	}
	if a.TokenNonce != agenttoken.LauncherParentPrefix+"l-1" || a.MakerID != 1 || a.Agent != "octo/rev@l-1-s-00000000a1" {
		t.Fatalf("approval %+v, want it bound to the launcher, made by octo, under the launcher's own name (#2879)", a)
	}
	app.forgetPR("acme/app", 42)
	if _, out := canMerge(t, srv.URL, 42); out["allowed"] != true {
		t.Fatalf("the reviewer start's approval doesn't count: %v", out)
	}
	// The API never takes it: it is bound to a connector account, which a
	// bare key can't show (#2375 review). No answer repeats the key.
	app.Approvals = &approvals.Store{}
	if code, out := post(t, srv.URL+"/api/v1/approve", key, `{"repo":"acme/app","pr":42,"agent":"rev-s-00000000a1","head":"abc123"}`); code != http.StatusForbidden || strings.Contains(fmt.Sprint(out), key) {
		t.Fatalf("API approval with the key: %d %v, want 403", code, out)
	}
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/status?repo=acme/app", nil)
	req.Header.Set("Authorization", "Bearer "+key)
	if r, err := http.DefaultClient.Do(req); err != nil || r.StatusCode != http.StatusForbidden {
		t.Fatalf("API read with the key: %v %v, want 403", r, err)
	} else {
		r.Body.Close()
	}
	if got := app.Approvals.For("acme/app", 42, "abc123"); len(got) != 0 {
		t.Fatalf("API approval saved: %+v", got)
	}
	// It stops once the run ended.
	db := app.Launch.Store.(*startsDB)
	db.mu.Lock()
	for i := range db.starts {
		if db.starts[i].ID == "s-00000000a1" {
			db.starts[i].Ended = time.Now()
		}
	}
	db.mu.Unlock()
	if _, err := app.approveWithKey(octo, "octo/rev-s-00000000a1", key); err == nil || strings.Contains(err.Error(), key) {
		t.Fatalf("approval after the run ended: %v", err)
	}
	app.Approvals = &approvals.Store{}
	if _, err := app.approveWithKey(octo, "octo/rev-s-00000000a1", key); err == nil {
		t.Fatal("approval after the run ended: allowed")
	}
	db.mu.Lock()
	for i := range db.starts {
		if db.starts[i].ID == "s-00000000a1" {
			db.starts[i].Ended = time.Time{}
		}
	}
	db.mu.Unlock()
	if _, err := app.approveWithKey(octo, "octo/rev-s-00000000a1", key); err != nil {
		t.Fatalf("approval again while the run runs: %v", err)
	}
	// Removing the launcher stops it counting.
	db.mu.Lock()
	delete(db.saved, "l-1")
	db.mu.Unlock()
	app.forgetPR("acme/app", 42)
	if _, out := canMerge(t, srv.URL, 42); out["allowed"] != false {
		t.Fatalf("counts after its launcher was removed: %v", out)
	}
}

// #2375: the key works only for its own start, repository and reviewer
// role, only from the account its run called in as, only while its start
// runs, while its launcher exists, and while no run with its start took a
// task. No refusal holds the key.
func TestReviewerStartApprovalKeyRefused(t *testing.T) {
	t.Parallel()

	_, app, db := reviewerKeySite(t, "octo", 1)
	octo := connectorCtx("octo", 1)
	key := startInfoAs(t, app, "s-00000000a1").ApprovalKey
	if key == "" {
		t.Fatal("no approval key")
	}
	refused := func(name string, ctx context.Context, agent, k string) {
		t.Helper()
		_, _, err := app.mcpApprovalKey(ctx, "acme/app", agent, k)
		if err == nil {
			t.Errorf("%s: allowed", name)
			return
		}
		if strings.Contains(err.Error(), key) || (k != "" && strings.Contains(err.Error(), k)) {
			t.Errorf("%s: the refusal holds the key", name)
		}
	}
	refused("no start ID in the name", octo, "octo/rev", key)
	refused("another start's ID in the name", octo, "octo/rev-s-00000000b1", key)
	refused("another account", connectorCtx("lead", 9), "lead/rev-s-00000000a1", key)
	refused("not a key", octo, "octo/rev-s-00000000a1", "mpt_nonsense.x")
	if _, err := app.launcherKeyBinding(context.Background(), "acme/other", mustClaims(t, app, key), 1); err == nil {
		t.Error("another repository: allowed")
	}
	// A worker's start key isn't an approval key.
	c := mustClaims(t, app, key)
	c.Parent = "abc"
	if _, err := app.launcherKeyBinding(context.Background(), "acme/app", c, 1); err == nil {
		t.Error("a start key with a worker key: allowed")
	}
	// A builder start's key (made by hand: start_info never gives one).
	tok, bc, err := app.Tokens.MakeLauncherStart(agenttoken.Repo{Name: "acme/app", Host: "github.com", ID: "4242"}, "l-1", "s-00000000b1", 1, "octo", 1, time.Now().Add(time.Hour), time.Now())
	if err != nil || app.Issued.Add(bc, time.Now()) != nil {
		t.Fatal(err)
	}
	refused("a builder start", octo, "octo/rev-s-00000000b1", tok)

	// A key made for another account (its launcher runs as octo).
	tok, oc, err := app.Tokens.MakeLauncherStart(agenttoken.Repo{Name: "acme/app", Host: "github.com", ID: "4242"}, "l-1", "s-00000000a1", 9, "octo", 1, time.Now().Add(time.Hour), time.Now())
	if err != nil || app.Issued.Add(oc, time.Now()) != nil {
		t.Fatal(err)
	}
	refused("made for another account", connectorCtx("lead", 9), "lead/rev-s-00000000a1", tok)
	refused("made for another account, sent by octo", octo, "octo/rev-s-00000000a1", tok)
	// Any account, through the binding itself: never without one.
	if _, err := app.launcherKeyBinding(context.Background(), "acme/app", mustClaims(t, app, key), 0); err == nil {
		t.Error("no account: allowed")
	}

	if _, _, err := app.mcpApprovalKey(octo, "acme/app", "octo/rev-s-00000000a1", key); err != nil {
		t.Fatalf("the key's own start: %v", err)
	}
	// The start's run called in as another account.
	setMCP := func(login string, id int64) {
		db.mu.Lock()
		for i := range db.starts {
			if db.starts[i].ID == "s-00000000a1" {
				db.starts[i].MCPLogin, db.starts[i].MCPID = login, id
			}
		}
		db.mu.Unlock()
	}
	setMCP("lead", 9)
	refused("its run called in as another account", octo, "octo/rev-s-00000000a1", key)
	setMCP("", 0)
	// The launcher runs as another account now, or as none.
	for name, change := range map[string]func(l *launcher.Launcher){
		"runs_as changed": func(l *launcher.Launcher) { l.RunsAs, l.RunsAsID = "lead", 9 },
		"runs_as removed": func(l *launcher.Launcher) { l.RunsAs, l.RunsAsID = "", 0 },
	} {
		db.mu.Lock()
		was := db.saved["l-1"]
		l := was
		change(&l)
		db.saved["l-1"] = l
		db.mu.Unlock()
		refused(name, octo, "octo/rev-s-00000000a1", key)
		db.mu.Lock()
		db.saved["l-1"] = was
		db.mu.Unlock()
	}
	// A run with its start took a task.
	db.mu.Lock()
	db.claimed = append(db.claimed, "octo/rev-s-00000000a1")
	db.mu.Unlock()
	refused("its start claimed", octo, "octo/rev-s-00000000a1", key)
	db.mu.Lock()
	db.claimed = nil
	// The run ended (its final report).
	for i := range db.starts {
		if db.starts[i].ID == "s-00000000a1" {
			db.starts[i].Ended = time.Now()
		}
	}
	db.mu.Unlock()
	refused("its run ended", octo, "octo/rev-s-00000000a1", key)
	// Cancelled.
	c = mustClaims(t, app, key)
	if _, err := app.Issued.Cancel(c.Nonce, "test", time.Now()); err != nil {
		t.Fatal(err)
	}
	refused("cancelled", octo, "octo/rev-s-00000000a1", key)
}

// #2375 review: only the account the launcher runs as gets a start's
// approval key, decided when start_info is called (not from the
// background call-in record). Another writer who names the start gets
// none and doesn't use up the start's one key; a launcher without
// runs_as, or whose account can't be told, gives none.
func TestReviewerStartApprovalKeyOnlyItsOwner(t *testing.T) {
	t.Parallel()

	_, app, db := reviewerKeySite(t, "octo", 1)
	st, _, err := app.readStart(context.Background(), "acme/app", "s-00000000a1")
	if err != nil {
		t.Fatal(err)
	}
	// Another writer asks first: start_info answers them (each start
	// answers its first caller), but with no key, and the start's one key
	// isn't used up.
	if ans, err := app.startInfo(connectorCtx("lead", 9), st, lease.AccountHolder(9), "lead"); err != nil || ans.ApprovalKey != "" {
		t.Fatalf("another writer: %v, key given %v", err, ans.ApprovalKey != "")
	}
	if used := app.CILogins.(*fakeCIStore).used; len(used) != 0 {
		t.Fatalf("another writer's start_info used up the start's key: %v", used)
	}
	// The owner's own start.
	db.mu.Lock()
	db.starts = append(db.starts, launcher.Start{ID: "s-00000000a2", Repo: "acme/app", LauncherID: "l-1", Role: launcher.RoleReviewer, Rule: "review", PR: 42, Head: "abc123", At: time.Now(), Result: launcher.ResultSent})
	db.mu.Unlock()
	key := startInfoAs(t, app, "s-00000000a2").ApprovalKey
	if key == "" {
		t.Fatal("the owner got no key")
	}
	if c := mustClaims(t, app, key); c.RunAs != 1 {
		t.Fatalf("key bound to account %d, want 1", c.RunAs)
	}
	// Right after start_info, before any call-in is saved, it works.
	if _, _, err := app.mcpApprovalKey(connectorCtx("octo", 1), "acme/app", "octo/rev-s-00000000a2", key); err != nil {
		t.Fatalf("right after start_info: %v", err)
	}
	// Another writer who has the key still can't use it.
	if _, _, err := app.mcpApprovalKey(connectorCtx("lead", 9), "acme/app", "lead/rev-s-00000000a2", key); err == nil {
		t.Fatal("another writer used the owner's key")
	}

	for name, change := range map[string]func(l *launcher.Launcher){
		"no runs_as":              func(l *launcher.Launcher) { l.RunsAs, l.RunsAsID = "", 0 },
		"runs as another account": func(l *launcher.Launcher) { l.RunsAs, l.RunsAsID = "lead", 9 },
		"account not known":       func(l *launcher.Launcher) { l.RunsAsID = 0 },
	} {
		db.mu.Lock()
		l := db.saved["l-1"]
		change(&l)
		l.ID = "l-2"
		db.saved["l-2"] = l
		db.starts = append(db.starts, launcher.Start{ID: "s-00000000c1", Repo: "acme/app", LauncherID: "l-2", Role: launcher.RoleReviewer, Rule: "review", PR: 42, Head: "abc123", At: time.Now(), Result: launcher.ResultSent})
		db.mu.Unlock()
		if key := startInfoAs(t, app, "s-00000000c1").ApprovalKey; key != "" {
			t.Errorf("%s: a key was given", name)
		}
		db.mu.Lock()
		db.starts = db.starts[:len(db.starts)-1]
		delete(db.saved, "l-2")
		db.mu.Unlock()
		app.CILogins = &fakeCIStore{used: map[string]bool{}}
	}
}

// mustClaims is key's claims.
func mustClaims(t *testing.T, app *Server, key string) agenttoken.Claims {
	t.Helper()
	c, err := app.Tokens.Check(key, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// #2375: with review.other_person on, an approval key counts as made by
// the person who added the launcher: a solo owner's routine never counts
// on that owner's own pull requests; another person's launcher does.
func TestReviewerStartApprovalKeyOtherPerson(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		by    string
		id    int64
		count bool
	}{{"octo", 1, false}, {"lead", 9, true}} {
		srv, app, _ := reviewerKeySite(t, c.by, c.id)
		app.TaskClaims = func(context.Context, string, []string) ([]events.Event, error) { return nil, nil }
		p := mergerule.Policy{Default: mergerule.Outcome{Kind: mergerule.ReviewerAgent}, Review: mergerule.Review{OtherPerson: true}}
		st := settings.From("acme/app", app.Settings.Base)
		st.Merge, st.UpdatedAt = &p, time.Now()
		if err := app.Settings.Set(st); err != nil {
			t.Fatal(err)
		}
		key := startInfoAs(t, app, "s-00000000a1").ApprovalKey
		if key == "" {
			t.Fatalf("%s: no approval key", c.by)
		}
		a, err := app.approveWithKey(connectorCtx("octo", 1), "octo/rev-s-00000000a1", key)
		if c.count {
			if err != nil || a.MakerID != c.id || a.Agent != c.by+"/rev@l-1-s-00000000a1" {
				t.Fatalf("%s's launcher: %+v %v", c.by, a, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), "review.other_person") {
			t.Fatalf("%s's own launcher on %s's pull request: %v", c.by, c.by, err)
		}
		app.forgetPR("acme/app", 42)
		if _, out := canMerge(t, srv.URL, 42); out["allowed"] != c.count {
			t.Fatalf("%s's launcher: allowed %v, want %v: %v", c.by, out["allowed"], c.count, out)
		}
	}
}

// #2375: while sign-in is on, a launcher nobody is known to have added
// gives no approval key: nobody's write access would stand behind it.
// #2914: a launcher added with the server-wide access key has no person
// as its maker; its runs_as account (the one its runs sign in as, with
// write access) stands behind its reviewers' approval keys instead, so
// they count on a server with sign-in. Without runs_as there is no key
// (TestConnectorReviewerApprovalKeyNeedsRunsAs).
func TestReviewerStartApprovalKeyMakerFromRunsAs(t *testing.T) {
	t.Parallel()

	for _, by := range []string{"", launcherBy} {
		srv, app, _ := reviewerKeySite(t, by, 0)
		app.Auth = &auth.Sessions{}
		key := startInfoAs(t, app, "s-00000000a1").ApprovalKey
		if key == "" {
			t.Fatalf("added by %q: no approval key for a launcher with runs_as", by)
		}
		a, err := app.approveWithKey(connectorCtx("octo", 1), "octo/rev-s-00000000a1", key)
		if err != nil {
			t.Fatalf("added by %q: approval with the key: %v", by, err)
		}
		if a.MakerID != 1 {
			t.Fatalf("added by %q: approval made by %d, want the runs_as account (1)", by, a.MakerID)
		}
		app.forgetPR("acme/app", 42)
		if _, out := canMerge(t, srv.URL, 42); out["allowed"] != true {
			t.Fatalf("added by %q: the approval doesn't count: %v", by, out)
		}
	}
}

// #2271: same_reviewer reads the pull request's timeline at most once, even
// when several approvals saved without a base have to be compared.
func TestSameReviewerReadsTimelineOnce(t *testing.T) {
	t.Parallel()

	_, app, h := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	h.timeline = `[]`
	at := time.Now().Add(-time.Hour)
	for _, name := range []string{"octo/reviewer-s-1111", "octo/other-s-2222", "octo/third-s-3333"} {
		app.Approvals.Add(approvals.Approval{Repo: "acme/app", PR: 42, SHA: "abc123", Agent: name, At: at, MakerID: 1})
	}
	now := approvals.Approval{Repo: "acme/app", PR: 42, SHA: "abc123", Agent: "octo/reviewer-s-4444", At: time.Now(), Base: "main", MakerID: 1}
	app.Approvals.Add(now)
	app.approveAnswer(context.Background(), now)
	if h.timelineReads != 1 {
		t.Fatalf("timeline read %d times, want once", h.timelineReads)
	}
}

// #2792: two approvals on one head from agent names with the same start ID
// are one run Mergepace started, so one reviewer, even through two
// different access keys; approve_pr answers same_reviewer for the second,
// naming the start. Names without a start ID, or with different ones,
// count as before.
func TestOneRunIsOneReviewer(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		first, second string
		same          bool
	}{
		{"reviewer-s-1111aaaa", "reviewer-2-s-1111aaaa", true},
		{"reviewer-s-1111aaaa", "Other-S-1111AAAA", true}, // any case
		{"reviewer-a", "reviewer-b", false},
		{"reviewer-s-1111aaaa", "reviewer-2-s-2222bbbb", false},
	} {
		srv, app, _ := mergeSite(t)
		app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
		app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
		app.Tokens, _ = agenttoken.NewSigner(testKey)
		tok, tc, _ := listed(t, app)(app.Tokens.MakeBy("acme/app", "rev", 5, time.Now()))
		holdClaims(t, app, tc)
		p := mergerule.Policy{Default: mergerule.Outcome{Kind: mergerule.ReviewerAgent, Reviewers: 2}}
		st := settings.From("acme/app", app.Settings.Base)
		st.Merge, st.UpdatedAt = &p, time.Now()
		if err := app.Settings.Set(st); err != nil {
			t.Fatal(err)
		}
		approve := func(key, agent string) map[string]any {
			code, out := post(t, srv.URL+"/api/v1/approve", key, `{"repo":"acme/app","pr":42,"agent":"`+agent+`","head":"abc123"}`)
			if code != http.StatusOK {
				t.Fatalf("approving as %s: %d %v", agent, code, out)
			}
			return out
		}
		if out := approve(tok, c.first); out["status"] != "approved" {
			t.Fatalf("%s: first approval: %v", c.first, out)
		}
		// Through another key: the server-wide access key.
		out := approve("tok", c.second)
		app.forgetPR("acme/app", 42)
		_, merge := canMerge(t, srv.URL, 42)
		why, _ := merge["why"].(string)
		if !c.same {
			if out["status"] != "approved" || merge["allowed"] != true {
				t.Errorf("%s then %s: %v, can_merge %v; want two reviewers", c.first, c.second, out, merge)
			}
			continue
		}
		msg, _ := out["message"].(string)
		if cw, _ := out["counts_with"].(string); out["status"] != "same_reviewer" || cw == "" || strings.Contains(cw, "-s-1111") || !strings.Contains(msg, "the same run, start s-1111aaaa") || !strings.Contains(msg, "another run") {
			t.Errorf("%s then %s: %v, want same_reviewer naming start s-1111aaaa", c.first, c.second, out)
		}
		if merge["allowed"] != false || !strings.Contains(why, "(1 so far)") {
			t.Errorf("%s then %s: can_merge %v, want one reviewer (1 so far)", c.first, c.second, merge)
		}
	}
}

// #2857: one run Mergepace started is one agent, for claims as for
// approvals (sameRun). A run that claims a task under one name through one
// key can't approve under another name of the same run (same start ID)
// through another key, and an approval it made before claiming stops
// counting; case and spaces don't get around it. Another run's name, or a
// name without a start ID, is checked as before.
func TestRunThatClaimedCantApproveUnderAnotherName(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		claim, approve string
		refused        bool
	}{
		{"builder-s-1111aaaa", "reviewer-s-1111aaaa", true},
		{"builder-s-1111aaaa", " Reviewer-S-1111AAAA ", true},
		{"Builder-S-1111AAAA", "reviewer-2-s-1111aaaa", true},
		{"builder-s-1111aaaa", "reviewer-s-2222bbbb", false},
		{"builder", "reviewer", false},
		{"builder-s-1111aaaa", "reviewer", false},
	} {
		srv, app, _ := mergeSite(t)
		app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
		app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
		app.Tokens, _ = agenttoken.NewSigner(testKey)
		now := time.Now()
		builder, bc, _ := listed(t, app)(app.Tokens.MakeBy("acme/app", "rev", 5, now))
		reviewer, rc, _ := listed(t, app)(app.Tokens.MakeBy("acme/app", "rev", 5, now))
		holdClaims(t, app, bc, rc)
		p := mergerule.Policy{Default: mergerule.Outcome{Kind: mergerule.ReviewerAgent}}
		st := settings.From("acme/app", app.Settings.Base)
		st.Merge, st.UpdatedAt = &p, now
		if err := app.Settings.Set(st); err != nil {
			t.Fatal(err)
		}
		approve := func() (int, map[string]any) {
			return post(t, srv.URL+"/api/v1/approve", reviewer, `{"repo":"acme/app","pr":42,"agent":"`+c.approve+`","head":"abc123"}`)
		}
		ask := func() map[string]any { app.forgetPR("acme/app", 42); _, out := canMerge(t, srv.URL, 42); return out }

		// Before the claim, the approval counts.
		if code, out := approve(); code != http.StatusOK {
			t.Fatalf("%q before %q claimed: %d %v", c.approve, c.claim, code, out)
		}
		if out := ask(); out["allowed"] != true {
			t.Fatalf("%q before %q claimed: can_merge %v", c.approve, c.claim, out)
		}
		if code, out := post(t, srv.URL+"/api/v1/claim", builder, `{"repo":"acme/app","agent":"`+c.claim+`","task":"#6","paths":["api/**"]}`); code != http.StatusOK {
			t.Fatalf("claim as %q: %d %v", c.claim, code, out)
		}
		code, out := approve()
		msg, _ := out["error"].(string)
		merge := ask()
		if !c.refused {
			if code != http.StatusOK || merge["allowed"] != true {
				t.Errorf("%q after %q claimed: %d %v, can_merge %v; want taken", c.approve, c.claim, code, out, merge)
			}
			continue
		}
		if code != http.StatusConflict || !strings.Contains(msg, "start s-1111aaaa") || !strings.Contains(msg, "Approve from another run, not the one that built it.") {
			t.Errorf("%q after %q claimed: %d %v; want refused naming start s-1111aaaa", c.approve, c.claim, code, out)
		}
		if merge["allowed"] != false {
			t.Errorf("%q after %q claimed: can_merge %v; the run's approval still counts", c.approve, c.claim, merge)
		}
	}
}

// #2857: a run's claim kept only in the saved event log (StartClaimed)
// blocks its other names too, and a saved log that can't be read refuses
// (fail closed), saying to try again.
func TestRunClaimInSavedLogBlocksApproval(t *testing.T) {
	t.Parallel()

	_, app, _ := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	db := newStartsDB()
	db.claimed = []string{"octo/builder-s-1111aaaa"}
	app.Launch.Store = db
	ctx := connectorCtx("rev", 7)
	if _, err := app.approve(ctx, "acme/app", 42, "rev/reviewer-s-1111aaaa", "abc123"); err == nil || !strings.Contains(err.Error(), "start s-1111aaaa") {
		t.Fatalf("the run's saved claim: %v, want refused", err)
	}
	if _, err := app.approve(ctx, "acme/app", 42, "rev/reviewer-s-2222bbbb", "abc123"); err != nil {
		t.Fatalf("another run: %v, want taken", err)
	}
	db.setDown()
	if _, err := app.approve(ctx, "acme/app", 42, "rev/reviewer-s-3333cccc", "abc123"); err == nil || !strings.Contains(err.Error(), "Try again in a minute") {
		t.Fatalf("saved log unreadable: %v, want refused, try again", err)
	}
}

// #2886: approve_pr's answer agrees with can_merge's count. Run A approves
// through two keys under two names (the second is the same run: one
// reviewer). Run B, as on #2862, then approves under the same two names
// with its own start ID through the same two keys: nothing new is kept
// (approvals.Decide keeps run A's rows), so neither adds a reviewer. The
// second, kept as run A's "reviewer-2", used to be answered "approved"
// while can_merge still said "(1 so far)".
func TestApproveAnswerAgreesWithCountForKeptRow(t *testing.T) {
	t.Parallel()

	srv, app, _ := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	now := time.Now()
	key1, c1, _ := listed(t, app)(app.Tokens.MakeBy("acme/app", "rev", 5, now))
	key2, c2, _ := listed(t, app)(app.Tokens.MakeBy("acme/app", "rev", 5, now))
	holdClaims(t, app, c1, c2)
	p := mergerule.Policy{Default: mergerule.Outcome{Kind: mergerule.ReviewerAgent, Reviewers: 2}}
	st := settings.From("acme/app", app.Settings.Base)
	st.Merge, st.UpdatedAt = &p, now
	if err := app.Settings.Set(st); err != nil {
		t.Fatal(err)
	}
	approve := func(key, agent string) map[string]any {
		code, out := post(t, srv.URL+"/api/v1/approve", key, `{"repo":"acme/app","pr":42,"agent":"`+agent+`","head":"abc123"}`)
		if code != http.StatusOK {
			t.Fatalf("approving as %s: %d %v", agent, code, out)
		}
		return out
	}
	count := func() string {
		app.forgetPR("acme/app", 42)
		_, out := canMerge(t, srv.URL, 42)
		if out["allowed"] != false {
			t.Fatalf("can_merge %v, want one reviewer", out)
		}
		why, _ := out["why"].(string)
		return why
	}
	if out := approve(key1, "reviewer-s-1111aaaa"); out["status"] != "approved" {
		t.Fatalf("run A, key 1: %v", out)
	}
	if out := approve(key2, "reviewer-2-s-1111aaaa"); out["status"] != "same_reviewer" {
		t.Fatalf("run A, key 2: %v, want same_reviewer", out)
	}
	if out := approve(key1, "reviewer-s-2222bbbb"); out["status"] != "same_reviewer" {
		t.Fatalf("run B, key 1: %v, want same_reviewer", out)
	}
	out := approve(key2, "reviewer-2-s-2222bbbb")
	msg, _ := out["message"].(string)
	if cw, _ := out["counts_with"].(string); out["status"] != "same_reviewer" || cw != "rev/reviewer" {
		t.Fatalf("run B, key 2: %v, want same_reviewer with run A's rev/reviewer", out)
	}
	for _, want := range []string{"as rev/reviewer-2,", "keeps that approval instead of this one", "the same run, start s-1111aaaa", "an agent name that hasn't approved this commit yet"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message %q lacks %q", msg, want)
		}
	}
	if why := count(); !strings.Contains(why, "(1 so far)") {
		t.Fatalf("can_merge: %q, want (1 so far)", why)
	}
	// Another name of run B through key 2 is a new row: it adds a reviewer,
	// and both say so (the count isn't changed by this fix).
	if out := approve(key2, "third-s-2222bbbb"); out["status"] != "approved" {
		t.Fatalf("run B under a new name: %v, want approved", out)
	}
	app.forgetPR("acme/app", 42)
	if _, out := canMerge(t, srv.URL, 42); out["allowed"] != true {
		t.Fatalf("can_merge after a new name: %v, want two reviewers", out)
	}
}

// #2886: an approval that doesn't count for a reason of its own (here its
// session claimed a task since it was kept) isn't answered "approved":
// not_counted, saying why, as can_merge doesn't count it either.
func TestApproveAnswerNotCounted(t *testing.T) {
	t.Parallel()

	_, app, _ := mergeSite(t)
	claimed := map[string]bool{}
	app.AgentClaimed = func(_ context.Context, _, agent string) (bool, error) { return claimed[agent], nil }
	ctx := context.Background()
	a := approvals.Approval{Repo: "acme/app", PR: 42, SHA: "abc123", Agent: "octo/reviewer", At: time.Now(), MakerID: 1}
	app.Approvals.Add(a)
	if out := app.approveAnswer(ctx, a); out["status"] != "approved" {
		t.Fatalf("before the claim: %v, want approved", out)
	}
	claimed["octo/reviewer"] = true
	out := app.approveAnswer(ctx, a)
	msg, _ := out["message"].(string)
	if out["status"] != "not_counted" || out["counts_with"] != nil || !strings.Contains(msg, "claimed a task in this repository") || !strings.Contains(msg, "#42") {
		t.Fatalf("after the claim: %v, want not_counted saying it claimed a task", out)
	}
}

// An old connector approval with no account (from before #1633) under the
// same stable name doesn't count, so approvals.Decide saves a new approval
// rather than keeping it: the new one is handed and counted, and the answer
// says approved, as the count does.
func TestApproveAnswerIgnoresUncountedRowOfSameName(t *testing.T) {
	t.Parallel()

	_, app, _ := mergeSite(t)
	ctx := context.Background()
	now := time.Now()
	old := approvals.Approval{Repo: "acme/app", PR: 42, SHA: "abc123", Agent: "octo/reviewer-s-1111aaaa", At: now.Add(-time.Minute)}
	a := approvals.Approval{Repo: "acme/app", PR: 42, SHA: "abc123", Agent: "octo/reviewer-s-2222bbbb", At: now, MakerID: 1}
	app.Approvals.Add(old)
	app.Approvals.Add(a)
	if out := app.approveAnswer(ctx, a); out["status"] != "approved" || out["counts_with"] != nil {
		t.Fatalf("answer = %v, want approved (the row with no account was never kept for it)", out)
	}
}

// #2879: a rule that needs 2 reviewer agents. Runs of two different
// reviewer launchers (two routines on one account), each with its approval
// key, are two reviewers even
// under one agent name, so the pull request may merge, and the second run
// is handed the head after the first approved; two runs of one launcher
// stay one reviewer (#2792's fix stays), and the second isn't handed it.
func TestTwoReviewerLaunchersAreTwoReviewers(t *testing.T) {
	t.Parallel()

	for _, two := range []bool{true, false} {
		srv, app, _ := mergeSite(t)
		db := withReviewerKey(t, app, "octo", 1)
		// Reviewer launchers of their own: an account that runs a launcher
		// of several roles can use only that launcher's starts (#662).
		l1 := db.saved["l-1"]
		l1.Role, l1.Roles = launcher.RoleReviewer, nil
		db.saved["l-1"] = l1
		second := "l-1"
		if two {
			second = "l-2"
			db.saved["l-2"] = launcher.Launcher{ID: "l-2", Repo: "acme/app", Host: "github.com", RepoID: "4242", Kind: "claude_code_task", Tier: "strong",
				Role: launcher.RoleReviewer, RunsAs: "octo", RunsAsID: 1, CreatedBy: "octo", CreatedByID: 1}
		}
		db.mu.Lock()
		db.starts = append(db.starts, launcher.Start{ID: "s-00000000a2", Repo: "acme/app", LauncherID: second, Role: launcher.RoleReviewer, Rule: "review", PR: 42, Head: "abc123", At: time.Now().Add(-time.Minute), Result: launcher.ResultSent})
		db.mu.Unlock()
		p := mergerule.Policy{Default: mergerule.Outcome{Kind: mergerule.ReviewerAgent, Reviewers: 2}}
		st := settings.From("acme/app", app.Settings.Base)
		st.Merge, st.UpdatedAt = &p, time.Now()
		if err := app.Settings.Set(st); err != nil {
			t.Fatal(err)
		}
		octo := connectorCtx("octo", 1)
		key1 := startInfoAs(t, app, "s-00000000a1").ApprovalKey
		key2 := startInfoAs(t, app, "s-00000000a2").ApprovalKey
		if key1 == "" || key2 == "" {
			t.Fatal("no approval keys")
		}
		if _, err := app.approveWithKey(octo, "octo/reviewer-s-00000000a1", key1); err != nil {
			t.Fatalf("first run: %v", err)
		}
		// The second run asks can_merge: handed the head only as another reviewer.
		app.forgetPR("acme/app", 42)
		ma, err := app.decideMerge(context.Background(), "acme/app", 42)
		if err != nil {
			t.Fatal(err)
		}
		h := app.handOutIf(octo, "octo/reviewer-s-00000000a2", false, ma, false, func() (binding, bool) {
			b, _, err := app.mcpApprovalKey(octo, "acme/app", "octo/reviewer-s-00000000a2", key2)
			return b, err == nil
		})
		if handed := h != nil && h.Status == handoutYours; handed != two {
			t.Fatalf("two launchers %v: hand-out %+v", two, h)
		}
		a, err := app.approveWithKey(octo, "octo/reviewer-s-00000000a2", key2)
		if err != nil {
			t.Fatalf("second run: %v", err)
		}
		if v := app.approvalVerdict(context.Background(), a); v.same == two {
			t.Errorf("two launchers %v: approve_pr's answer same_reviewer %v", two, v.same)
		}
		app.forgetPR("acme/app", 42)
		_, out := canMerge(t, srv.URL, 42)
		why, _ := out["why"].(string)
		if two && out["allowed"] != true {
			t.Errorf("two launchers: can_merge %v, want two reviewers", out)
		}
		if !two && (out["allowed"] != false || !strings.Contains(why, "(1 so far)")) {
			t.Errorf("one launcher twice: can_merge %v, want one reviewer (1 so far)", out)
		}
	}
}

// #2879: names compare without the launcher in them, so a launcher's own
// name and the name its run typed (or another session's of that name) are
// one reviewer; only approvals through two different launchers are two.
func TestSameReviewerName(t *testing.T) {
	t.Parallel()
	x := approvals.Approval{Agent: "octo/reviewer@l-1-s-000000a1", TokenNonce: agenttoken.LauncherParentPrefix + "l-1", MakerID: 1}
	for _, c := range []struct {
		other approvals.Approval
		same  bool
	}{
		{approvals.Approval{Agent: "octo/reviewer@l-1-s-000000a4", TokenNonce: agenttoken.LauncherParentPrefix + "l-1", MakerID: 1}, true},  // same launcher, another run
		{approvals.Approval{Agent: "octo/reviewer-s-000000a3", MakerID: 1}, true},                                                           // its typed name, through the connector
		{approvals.Approval{Agent: "octo/reviewer", TokenNonce: "key-1", MakerID: 1}, true},                                                 // that name through a reviewer key
		{approvals.Approval{Agent: "octo/reviewer@l-2-s-000000a2", TokenNonce: agenttoken.LauncherParentPrefix + "l-2", MakerID: 1}, false}, // another launcher
		{approvals.Approval{Agent: "octo/reviewer-s-000000a5", TokenNonce: agenttoken.CIParentPrefix + "l-3", MakerID: 1}, false},           // another launcher, in CI
		{approvals.Approval{Agent: "octo/other-s-000000a6", TokenNonce: "key-2", MakerID: 1}, false},                                        // another name
	} {
		if got := sameReviewerName(x, c.other); got != c.same {
			t.Errorf("%s (%s) vs %s: same %v, want %v", x.Agent, x.TokenNonce, c.other.Agent, got, c.same)
		}
	}
}

// #3216: a refusal of a run's own approval says the run reviewed
// (refusedReviewed); one the hand-out records, before any review, doesn't.
func TestRefusedSaysWhetherReviewed(t *testing.T) {
	t.Parallel()

	_, app, _ := mergeSite(t)
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { return now }
	app.Launch.Store = newStartsDB(
		launcher.Start{ID: "s-00000000b1", Repo: "acme/app", LauncherID: "l-1", Role: launcher.RoleReviewer, PR: 42, At: now.Add(-time.Minute), MCPID: 1},
		launcher.Start{ID: "s-00000000b2", Repo: "acme/app", LauncherID: "l-1", Role: launcher.RoleReviewer, PR: 43, At: now.Add(-time.Minute), MCPID: 1})
	app.approveRefusedByRun(connectorCtx("octo", 1), "acme/app", 42, "octo/reviewer-s-00000000b1", 1)
	app.noteAccountRefused(connectorCtx("octo", 1), waitingAnswer(43, "abc"), "octo/reviewer-s-00000000b2",
		launcher.Start{ID: "s-00000000b2", Repo: "acme/app", LauncherID: "l-1", Role: launcher.RoleReviewer, PR: 43, At: now.Add(-time.Minute), MCPID: 1})
	got := map[int]string{}
	for _, e := range app.Events.KeptLonger("acme/app") {
		if e.Kind == events.ApproveRefused {
			got[e.PR] = e.Detail
		}
	}
	if len(got) != 2 || got[42] != refusedReviewed || got[43] != "" {
		t.Fatalf("refusals: %v, want #42 %q (its own approval) and #43 empty (the hand-out)", got, refusedReviewed)
	}
}
