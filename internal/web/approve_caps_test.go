package web

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/approvals"
	"github.com/mergepace/mergepace/internal/integration/secret"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/mergerule"
	"github.com/mergepace/mergepace/internal/settings"
	"github.com/mergepace/mergepace/internal/store"
)

// #2145: an access key can't approve through the API under a name ending
// with the ID of a start made for another account's run, as a connector
// session can't (#2115); the key of the account that owns the start, and a
// start key for its own start, approve. A start whose owner can't be read
// refuses (fail closed).
func TestKeyApproveUnderAnotherAccountsStart(t *testing.T) {
	t.Parallel()

	now := time.Now()
	// site is a server whose starts and launchers are store's (set before
	// any call: background call-in work reads them).
	site := func(store func(*startsDB) LauncherStore, starts ...launcher.Start) (*httptest.Server, *Server, *startsDB) {
		srv, app, _ := mergeSite(t)
		app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
		app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
		app.Tokens, _ = agenttoken.NewSigner(testKey)
		db := newStartsDB(starts...)
		db.saved["l-1"] = launcher.Launcher{ID: "l-1", Repo: "acme/app", Roles: []launcher.Role{launcher.RoleReviewer}}
		app.Launch.Store = store(db)
		return srv, app, db
	}
	approve := func(srv *httptest.Server, tok, agent string) (int, map[string]any) {
		return post(t, srv.URL+"/api/v1/approve", tok, `{"repo":"acme/app","pr":42,"agent":"`+agent+`","head":"abc123"}`)
	}
	asIs := func(db *startsDB) LauncherStore { return db }

	signer, _ := agenttoken.NewSigner(testKey)
	workerKey, w, _ := signer.MakeWorker([]string{"acme/app"}, agenttoken.RoleReviewer, "lead", 9, now)
	srv, app, _ := site(asIs,
		launcher.Start{ID: "s-00000000a1", Repo: "acme/app", LauncherID: "l-1", Role: launcher.RoleReviewer, PR: 42, At: now, Result: launcher.ResultSent, MCPLogin: "rev", MCPID: 5},
		launcher.Start{ID: "s-00000000c1", Repo: "acme/app", LauncherID: "l-1", Role: launcher.RoleReviewer, PR: 42, At: now, Result: launcher.ResultSent, MCPLogin: "rev", MCPID: 5, Holder: w.Nonce})
	holdClaims(t, app, w)
	lead, _, _ := listed(t, app)(app.Tokens.MakeBy("acme/app", "lead", 9, now))
	rev, _, _ := listed(t, app)(app.Tokens.MakeBy("acme/app", "rev", 5, now))
	startKey, sc, _ := app.Tokens.MakeStart(w, "acme/app", "s-00000000c1", now)
	holdClaims(t, app, sc)

	// Lead's reviewer key under rev's run's name: refused, nothing kept.
	if code, out := approve(srv, lead, "reviewer-s-00000000a1"); code != http.StatusConflict || !strings.Contains(fmt.Sprint(out["error"]), "another account's run") {
		t.Fatalf("another account's start ID: %d %v, want refused", code, out)
	}
	// A start key naming a start other than its own is checked by its
	// maker (lead), whose run it isn't either.
	if code, out := approve(srv, startKey, "reviewer-s-00000000a1"); code != http.StatusConflict || !strings.Contains(fmt.Sprint(out["error"]), "another account's run") {
		t.Fatalf("a start key under another start's ID: %d %v, want refused", code, out)
	}
	// #2146: the server-wide key, and a key made without sign-in, are
	// nobody's: refused under a start owned by an account.
	anon, _, _ := listed(t, app)(app.Tokens.Make("acme/app", "", now))
	for name, tok := range map[string]string{"server-wide key": "tok", "key made without sign-in": anon} {
		if code, out := approve(srv, tok, "reviewer-s-00000000a1"); code != http.StatusConflict || !strings.Contains(fmt.Sprint(out["error"]), "another account's run") {
			t.Fatalf("%s under an owned start's ID: %d %v, want refused", name, code, out)
		}
	}
	if n := len(app.Approvals.For("acme/app", 42, "abc123")); n != 0 {
		t.Fatalf("%d approvals stored, want none", n)
	}
	// The approve route refuses a worker key itself. #2205, item 7: so
	// startNameRefusal no longer exempts the worker key the start was
	// answered to (Holder): its maker (lead) isn't the start's owner, so
	// it is refused, as another worker key of lead's is.
	if code, _ := approve(srv, workerKey, "worker-s-00000000c1"); code != http.StatusForbidden {
		t.Fatalf("a worker key approving through the API: %d, want refused", code)
	}
	ctx := context.Background()
	if err := app.startNameRefusal(ctx, "acme/app", "worker-s-00000000c1", binding{nonce: w.Nonce, maker: 9, login: "lead", worker: true}, nil); err == nil || !strings.Contains(err.Error(), "another account's run") {
		t.Fatalf("the worker key the start was answered to: %v, want refused", err)
	}
	if err := app.startNameRefusal(ctx, "acme/app", "worker-s-00000000c1", binding{nonce: "other-worker", maker: 9, login: "lead", worker: true}, nil); err == nil || !strings.Contains(err.Error(), "another account's run") {
		t.Fatalf("another worker key of the same maker: %v, want refused", err)
	}
	// The start's own account's key, and the start key for its own start
	// (whoever made its worker key), approve.
	if code, out := approve(srv, rev, "reviewer-s-00000000a1"); code != http.StatusOK {
		t.Fatalf("the owner's key: %d %v", code, out)
	}
	if code, out := approve(srv, startKey, "reviewer-s-00000000c1"); code != http.StatusOK {
		t.Fatalf("the start key for its own start: %d %v", code, out)
	}

	// The owner of a start can't be read just now: refused, try again.
	srv, app, _ = site(func(db *startsDB) LauncherStore { return launchersUnread{db} },
		launcher.Start{ID: "s-00000000e1", Repo: "acme/app", LauncherID: "l-1", Role: launcher.RoleReviewer, PR: 42, At: now, Result: launcher.ResultSent})
	lead, _, _ = listed(t, app)(app.Tokens.MakeBy("acme/app", "lead", 9, now))
	if code, out := approve(srv, lead, "reviewer-s-00000000e1"); code != http.StatusConflict || !strings.Contains(fmt.Sprint(out["error"]), "Try again in a minute") {
		t.Fatalf("owner unreadable: %d %v, want refused", code, out)
	}
}

// #2124, item 6: a decision under Only another person keeps who built the
// pull request for the hand-outs, the pace and notifications; one with the
// option off forgets them.
func TestDecisionKeepsBuilders(t *testing.T) {
	t.Parallel()

	o := newOtherPersonSite(t)
	o.claim(o.revBuilder, "#6", "web/app.ts")
	o.ask(t)
	rid := o.app.readRepoID(context.Background(), "acme/app")
	on := []reviewOn{{commit: "abc123", at: time.Now()}} // a review on the head decided
	id := func(n int64) func() int64 { return func() int64 { return n } }
	if built, known := o.app.builtOf("acme/app", rid, 42, "Rev", on, nil); !built || !known {
		t.Fatalf("rev: built %v, known %v", built, known)
	}
	// #2181: rev's account ID (5, its key's maker) is kept too, so rev
	// renamed is still one of them; lead (9) isn't, and an account whose
	// ID can't be told isn't known.
	if built, known := o.app.builtOf("acme/app", rid, 42, "rev-renamed", on, id(5)); !built || !known {
		t.Fatalf("rev renamed: built %v, known %v", built, known)
	}
	if built, known := o.app.builtOf("acme/app", rid, 42, "lead", on, id(9)); built || !known {
		t.Fatalf("lead: built %v, known %v", built, known)
	}
	if _, known := o.app.builtOf("acme/app", rid, 42, "lead", on, id(0)); known {
		t.Fatal("lead, ID not known: known")
	}
	// A review on another head than the one decided: not known.
	if _, known := o.app.builtOf("acme/app", rid, 42, "rev", []reviewOn{{commit: "def4567890ab", at: time.Now()}}, nil); known {
		t.Fatal("another head: builders known")
	}
	o.rules(t, false)
	o.ask(t)
	if _, known := o.app.builtOf("acme/app", rid, 42, "rev", on, nil); known {
		t.Fatal("option off: builders still kept")
	}
}

// #1750: when the access key behind an approval can't be read, can_merge
// still refuses (fail closed) but says to try again in a minute; a key
// that doesn't exist refuses without that sentence.
func TestCanMergeSaysApprovalsCouldntBeChecked(t *testing.T) {
	t.Parallel()

	srv, app, h := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	tok, c, _ := listed(t, app)(app.Tokens.MakeBy("acme/app", "rev", 5, time.Now()))
	holdClaims(t, app, c)
	// CI failing never merges; anything else waits for a reviewer agent.
	p := mergerule.Policy{
		Rules:   []mergerule.Rule{{Name: "CI not green", When: mergerule.Cond{CI: mergerule.NotPassing}, Then: mergerule.Outcome{Kind: mergerule.Never}}},
		Default: mergerule.Outcome{Kind: mergerule.ReviewerAgent},
	}
	st := settings.From("acme/app", app.Settings.Base)
	st.Merge, st.UpdatedAt = &p, time.Now()
	if err := app.Settings.Set(st); err != nil {
		t.Fatal(err)
	}
	if code, out := post(t, srv.URL+"/api/v1/approve", tok, `{"repo":"acme/app","pr":42,"agent":"reviewer","head":"abc123"}`); code != http.StatusOK {
		t.Fatalf("approving: %d %v", code, out)
	}
	ask := func() map[string]any { app.forgetMerge("acme/app"); _, out := canMerge(t, srv.URL, 42); return out }
	if out := ask(); out["allowed"] != true || strings.Contains(fmt.Sprint(out["why"]), approvalsUncheckedWhy) {
		t.Fatalf("with the key readable: %v", out)
	}
	keys := func(b agenttoken.Backend) {
		r := &agenttoken.Registry{}
		if err := r.UseBackend(context.Background(), b, time.Now()); err != nil {
			t.Fatal(err)
		}
		app.Issued = r
	}
	keys(&downKeys{sharedKeys{rows: map[string]agenttoken.Issued{}}})
	if out := ask(); out["allowed"] != false || !strings.Contains(fmt.Sprint(out["why"]), approvalsUncheckedWhy) {
		t.Fatalf("with the key unreadable: %v, want refused with %q", out, approvalsUncheckedWhy)
	}
	// #2205, item 1: refused only because CI fails, the approvals that
	// couldn't be checked wouldn't change it: no "try again".
	h.mu.Lock()
	h.ci = "failure"
	h.mu.Unlock()
	if out := ask(); out["allowed"] != false || strings.Contains(fmt.Sprint(out["why"]), approvalsUncheckedWhy) {
		t.Fatalf("CI failing, key unreadable: %v, want refused without %q", out, approvalsUncheckedWhy)
	}
	h.mu.Lock()
	h.ci = "success"
	h.mu.Unlock()
	keys(&sharedKeys{rows: map[string]agenttoken.Issued{}}) // read fine: the key doesn't exist
	if out := ask(); out["allowed"] != false || strings.Contains(fmt.Sprint(out["why"]), approvalsUncheckedWhy) {
		t.Fatalf("with the key gone: %v, want refused without %q", out, approvalsUncheckedWhy)
	}
}

// #1750: the key-read and launcher-read warnings each have their own
// limit, so one doesn't hide the other within the minute, and each still
// logs at most once a minute per repository.
func TestApprovalWarningsHaveTheirOwnLimits(t *testing.T) {
	t.Parallel()

	_, app, _ := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	var logs bytes.Buffer
	var mu sync.Mutex
	app.Log = slog.New(slog.NewTextHandler(lockedWriter{&mu, &logs}, nil))
	now := time.Now()
	app.Now = func() time.Time { return now }
	app.Issued = &agenttoken.Registry{}
	if err := app.Issued.UseBackend(context.Background(), &downKeys{sharedKeys{rows: map[string]agenttoken.Issued{}}}, now); err != nil {
		t.Fatal(err)
	}
	app.Launch.Store = &fakeLaunchers{saved: map[string]launcher.Launcher{}, down: true}
	for _, a := range []approvals.Approval{
		{Agent: "rev/key", TokenNonce: "some-key", MakerID: 5},
		{Agent: "ci", TokenNonce: agenttoken.CIParentPrefix + "l-1"},
	} {
		a.Repo, a.PR, a.SHA, a.At = "acme/app", 42, "abc123", now
		app.Approvals.Add(a)
	}
	for range 3 {
		if !app.mergepaceApprovalsOn(context.Background(), "acme/app", 42, "abc123", nil, everyoneWrites, nil, func(approvals.Approval) bool { return false }) {
			t.Fatal("unchecked is false with the keys and launchers unreadable")
		}
	}
	mu.Lock()
	out := logs.String()
	mu.Unlock()
	for _, want := range []string{"couldn't check the access keys", "couldn't read the launchers"} {
		if n := strings.Count(out, want); n != 1 {
			t.Errorf("%q logged %d times, want once: %s", want, n, out)
		}
	}
}

// cappedLaunchers is a launcher store whose RepoLaunchers stops at
// maxRepoLaunchers (oldest first, as the store's does) but that reads
// launchers by ID too (LaunchersWithIDsReader).
type cappedLaunchers struct {
	*fakeLaunchers
	byID int // RepoLaunchersWithIDs calls
}

func (c *cappedLaunchers) RepoLaunchers(ctx context.Context, repo string) ([]launcher.Launcher, error) {
	ls, err := c.fakeLaunchers.RepoLaunchers(ctx, repo)
	slices.SortFunc(ls, func(a, b launcher.Launcher) int { return strings.Compare(a.ID, b.ID) })
	return ls[:min(len(ls), maxRepoLaunchers)], err
}

func (c *cappedLaunchers) RepoLaunchersWithIDs(ctx context.Context, repo string, ids []string) ([]launcher.Launcher, error) {
	c.byID++
	if len(ids) > store.MaxLauncherIDs { // as the store refuses
		return nil, store.ErrTooManyLauncherIDs
	}
	ls, err := c.fakeLaunchers.RepoLaunchers(ctx, repo)
	var out []launcher.Launcher
	for _, l := range ls {
		if slices.Contains(ids, l.ID) {
			out = append(out, l)
		}
	}
	return out, err
}

var _ LaunchersWithIDsReader = (*store.DB)(nil)

// #1750: the approval check looks the launchers behind approvals up by
// ID, so an approval through a launcher past the repository's first
// maxRepoLaunchers still counts.
func TestApprovalThroughLauncherPastTheCapCounts(t *testing.T) {
	t.Parallel()

	_, app, _ := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	now := time.Now()
	app.Now = func() time.Time { return now }
	saved := map[string]launcher.Launcher{}
	for i := range maxRepoLaunchers + 1 {
		id := fmt.Sprintf("l-%012x", i)
		saved[id] = launcher.Launcher{ID: id, Repo: "acme/app"}
	}
	db := &cappedLaunchers{fakeLaunchers: &fakeLaunchers{saved: saved}}
	app.Launch.Store = db
	last := fmt.Sprintf("l-%012x", maxRepoLaunchers)
	a := approvals.Approval{Agent: "ci", TokenNonce: agenttoken.CIParentPrefix + last, Repo: "acme/app", PR: 42, SHA: "abc123", At: now}
	app.Approvals.Add(a)
	if ls, _ := db.RepoLaunchers(context.Background(), "acme/app"); slices.ContainsFunc(ls, func(l launcher.Launcher) bool { return l.ID == last }) {
		t.Fatal("the capped list holds the last launcher: the test proves nothing")
	}
	var got []string
	unchecked := app.mergepaceApprovalsOn(context.Background(), "acme/app", 42, "abc123", nil, everyoneWrites, nil, func(a approvals.Approval) bool {
		got = append(got, a.Agent)
		return false
	})
	if strings.Join(got, ",") != "ci" || unchecked || db.byID != 1 {
		t.Fatalf("approval through the launcher past the cap: %v (unchecked %v, by-ID reads %d)", got, unchecked, db.byID)
	}
}

// #1750: store.DB.RepoLaunchersWithIDs finds a repository's launchers by ID
// past RepoLaunchers' cap, never another repository's, and refuses more
// than store.MaxLauncherIDs IDs.
func TestRepoLaunchersWithIDs(t *testing.T) {
	t.Parallel()

	db := sharedDB(t)
	ctx := context.Background()
	sealer, err := secret.NewSealer("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	created := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	save := func(id, repo string, at time.Time) {
		l := launcher.Launcher{ID: id, Repo: repo, Kind: "webhook", Role: launcher.RoleBuilder,
			URL: "https://hooks.example.com/start", Sealed: sealer.Seal(id, "s3cret-token-value"), Created: at, CreatedBy: "octo"}
		if err := db.SaveLauncher(ctx, l); err != nil {
			t.Fatal(err)
		}
	}
	for i := range maxRepoLaunchers + 1 {
		save(fmt.Sprintf("l-%012x", i), "acme/app", created.Add(time.Duration(i)*time.Minute))
	}
	save("l-ffffffffffff", "acme/other", created)
	last := fmt.Sprintf("l-%012x", maxRepoLaunchers)
	ls, err := db.RepoLaunchers(ctx, "acme/app")
	if err != nil || slices.ContainsFunc(ls, func(l launcher.Launcher) bool { return l.ID == last }) {
		t.Fatalf("RepoLaunchers: %d launchers, %v: the newest should be past its cap", len(ls), err)
	}
	got, err := db.RepoLaunchersWithIDs(ctx, "ACME/app", []string{last, "l-ffffffffffff", last, "l-000000000000", "l-eeeeeeeeeeee"})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, l := range got {
		ids = append(ids, l.ID)
	}
	if want := "l-000000000000," + last; strings.Join(ids, ",") != want {
		t.Fatalf("by ID: %v, want %s", ids, want)
	}
	many := make([]string, store.MaxLauncherIDs+1)
	for i := range many {
		many[i] = fmt.Sprintf("l-%012x", i)
	}
	if _, err := db.RepoLaunchersWithIDs(ctx, "acme/app", many); !errors.Is(err, store.ErrTooManyLauncherIDs) {
		t.Fatalf("too many IDs: %v", err)
	}
}
