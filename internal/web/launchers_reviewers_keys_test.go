package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/dispatch"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/lease"
)

// A reviewer key whose claims can't be read doesn't lift a hold (#2016):
// fail closed, as its approvals wouldn't count either.
func TestReviewersCantApproveUnreadableKey(t *testing.T) {
	t.Parallel()
	app, _, _ := launcherServer(t)
	now := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { return now }
	app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, errors.New("database down") }
	l := launcher.Launcher{ID: "l-rev", Repo: "acme/app", Role: launcher.RoleReviewer}
	st := launcher.Start{ID: "s-ac01", Repo: "acme/app", LauncherID: "l-rev", Role: launcher.RoleReviewer, At: now.Add(-time.Hour), MCPID: 42}
	app.Events.Add(events.Event{At: now.Add(-50 * time.Minute), Repo: "acme/app", Kind: events.ApproveRefused, PR: 7, Agent: "octo/reviewer-s-ac01", MakerID: 42})
	if err := app.Issued.Add(agenttoken.Claims{Nonce: "n-rev", Repo: "acme/app", Role: agenttoken.RoleReviewer, Issued: now.Add(-time.Hour).Unix(), Expires: now.Add(time.Hour).Unix()}, now); err != nil {
		t.Fatal(err)
	}
	if got := app.heldNoRetry(context.Background(), "acme/app", []launcher.Launcher{l}, []launcher.Start{st}); got["l-rev"] == "" {
		t.Fatalf("named %v, want l-rev held", got)
	}
	app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	if got := app.heldNoRetry(context.Background(), "acme/app", []launcher.Launcher{l}, []launcher.Start{st}); len(got) != 0 {
		t.Fatalf("named %v once the key's claims read", got)
	}
}

// reviewKeyFor counts access keys for the repository that aren't a
// builder's, and reviewer worker keys that list it, unless the key itself
// claimed tasks there (#2016).
func TestReviewKeyFor(t *testing.T) {
	t.Parallel()
	cases := []struct {
		key  agenttoken.Issued
		want bool
	}{
		{agenttoken.Issued{Repo: "Acme/App"}, true},
		{agenttoken.Issued{Repo: "acme/app", Role: agenttoken.RoleReviewer}, true},
		{agenttoken.Issued{Repo: "acme/app", Role: agenttoken.RoleBuilder}, false},
		{agenttoken.Issued{Repo: "acme/other"}, false},
		{agenttoken.Issued{Kind: agenttoken.KindWorker, Role: agenttoken.RoleReviewer, Repos: []string{"acme/other", "acme/app"}}, true},
		{agenttoken.Issued{Kind: agenttoken.KindWorker, Role: agenttoken.RoleBuilder, Repos: []string{"acme/app"}}, false},
		{agenttoken.Issued{Kind: agenttoken.KindWorker, Role: agenttoken.RoleReviewer, Repos: []string{"acme/other"}}, false},
		{agenttoken.Issued{Kind: agenttoken.KindStart, Role: agenttoken.RoleReviewer, Repo: "acme/app"}, false},
	}
	never := func(string) bool { return false }
	for _, c := range cases {
		if got := reviewKeyFor([]agenttoken.Issued{c.key}, "acme/app", never); got != c.want {
			t.Errorf("%+v: %v, want %v", c.key, got, c.want)
		}
	}
	// A key that claimed tasks in the repository can't approve there, so
	// it lifts nothing; another that didn't still does.
	claimed := func(nonce string) bool { return nonce == "n-claimed" }
	used := agenttoken.Issued{Nonce: "n-claimed", Repo: "acme/app"}
	worker := agenttoken.Issued{Nonce: "n-claimed", Kind: agenttoken.KindWorker, Role: agenttoken.RoleReviewer, Repos: []string{"acme/app"}}
	fresh := agenttoken.Issued{Nonce: "n-fresh", Repo: "acme/app", Role: agenttoken.RoleReviewer}
	if reviewKeyFor([]agenttoken.Issued{used, worker}, "acme/app", claimed) {
		t.Error("keys that claimed tasks lifted the hold")
	}
	if !reviewKeyFor([]agenttoken.Issued{used, fresh}, "acme/app", claimed) {
		t.Error("a key that claimed nothing didn't lift the hold")
	}
}

// Resuming a launcher or changing its tier through the launcher API forgets
// the repository's kept reviewer-hold answer, so the Setup warning goes at
// once, and records the event with the launcher's ID first, which
// launchersFixed reads (#2162). Pausing keeps the answer.
func TestLauncherResumeAndTierForgetHold(t *testing.T) {
	t.Parallel()
	app, u, db := launcherServer(t)
	now := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { return now }
	db.saved["l-1"] = sealedLauncher(t, app, "l-1", "acme/app")
	post := func(path, body string) {
		t.Helper()
		if code, b := call(t, "POST", u+"/l-1/"+path, sharedToken, body); code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, code, b)
		}
	}
	keepHold(app, "acme/app", map[string]dispatch.CantApprove{"l-1": dispatch.CantApproveSameAccount})
	post("pause", `{"repo":"acme/app"}`)
	if !holdKept(app, "acme/app") {
		t.Fatal("pausing forgot the kept answer")
	}
	post("resume", `{"repo":"acme/app"}`)
	if holdKept(app, "acme/app") {
		t.Fatal("resuming kept the answer")
	}
	resumed, ok := app.launchersFixed("acme/app")["l-1"]
	if !ok {
		t.Fatalf("launchersFixed after a resume: %v, want l-1", app.launchersFixed("acme/app"))
	}
	keepHold(app, "acme/app", map[string]dispatch.CantApprove{"l-1": dispatch.CantApproveSameAccount})
	post("tier", `{"repo":"acme/app","tier":"strong"}`)
	if holdKept(app, "acme/app") {
		t.Fatal("a tier change kept the answer")
	}
	if f := app.launchersFixed("acme/app")["l-1"]; f.Before(resumed) || len(app.launchersFixed("acme/app")) != 1 {
		t.Fatalf("launchersFixed after a tier change: %v", app.launchersFixed("acme/app"))
	}
}

// keyClaimedFor keeps an answer it could read for sameAccountTTL, so a held
// launcher doesn't read each key's claims on every pass (#2162); one it
// couldn't read counts as claimed and is asked again next time.
func TestKeyClaimedForKept(t *testing.T) {
	t.Parallel()
	app, _, _ := launcherServer(t)
	now := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { return now }
	var asked atomic.Int32
	var fail atomic.Bool
	app.KeyClaimed = func(context.Context, string, string) (bool, error) {
		asked.Add(1)
		if fail.Load() {
			return false, errors.New("database down")
		}
		return false, nil
	}
	ctx := context.Background()
	fail.Store(true)
	if !app.keyClaimedFor(ctx, "acme/app")("n-1") || !app.keyClaimedFor(ctx, "acme/app")("n-1") || asked.Load() != 2 {
		t.Fatalf("unreadable: want claimed and asked again, asked %d", asked.Load())
	}
	fail.Store(false)
	if app.keyClaimedFor(ctx, "acme/app")("n-1") || app.keyClaimedFor(ctx, "Acme/App")("n-1") || asked.Load() != 3 {
		t.Fatalf("readable: want not claimed and asked once, asked %d", asked.Load())
	}
	// Another repository, or the time passing, asks again: "not
	// claimed" only after keyNotClaimedTTL, as the key's first claim
	// makes it wrong (#2197).
	app.keyClaimedFor(ctx, "acme/other")("n-1")
	now = now.Add(keyNotClaimedTTL)
	app.keyClaimedFor(ctx, "acme/app")("n-1")
	if asked.Load() != 5 {
		t.Fatalf("asked %d times, want 5", asked.Load())
	}
	// "Claimed" is kept for sameAccountTTL.
	app.KeyClaimed = func(context.Context, string, string) (bool, error) {
		asked.Add(1)
		return true, nil
	}
	now = now.Add(keyNotClaimedTTL)
	if !app.keyClaimedFor(ctx, "acme/app")("n-1") || asked.Load() != 6 {
		t.Fatalf("claimed: asked %d, want 6", asked.Load())
	}
	now = now.Add(sameAccountTTL - time.Second)
	if !app.keyClaimedFor(ctx, "acme/app")("n-1") || asked.Load() != 6 {
		t.Fatalf("claimed kept: asked %d, want 6", asked.Load())
	}
	now = now.Add(time.Second)
	if !app.keyClaimedFor(ctx, "acme/app")("n-1") || asked.Load() != 7 {
		t.Fatalf("claimed after sameAccountTTL: asked %d, want 7", asked.Load())
	}
}

// A reviewer worker key that lists the repository second lifts the hold
// through Registry.LiveFor, as ReviewersCantApprove reads it (#2162).
func TestReviewKeyForLiveWorkerKey(t *testing.T) {
	t.Parallel()
	app, _, _ := launcherServer(t)
	now := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	never := func(string) bool { return false }
	if reviewKeyFor(app.Issued.LiveFor("acme/app", now), "acme/app", never) {
		t.Fatal("a key without any")
	}
	if err := app.Issued.Add(agenttoken.Claims{Nonce: "w-rev", Kind: agenttoken.KindWorker, Role: agenttoken.RoleReviewer, Repos: []string{"acme/other", "acme/app"}, Issued: now.Add(-time.Hour).Unix(), Expires: now.Add(time.Hour).Unix()}, now); err != nil {
		t.Fatal(err)
	}
	if !reviewKeyFor(app.Issued.LiveFor("acme/app", now), "acme/app", never) {
		t.Fatal("the reviewer worker key listing the repository second didn't count")
	}
	if reviewKeyFor(app.Issued.LiveFor("acme/app", now), "acme/app", func(n string) bool { return n == "w-rev" }) {
		t.Fatal("it counted though it claimed tasks there")
	}
}

// An answer heldReviewers read before forgetSameAccount isn't kept, so a
// resume landing during a read shows at once; one read after is (#2197).
func TestHeldReviewersDropsReadBeforeForget(t *testing.T) {
	t.Parallel()
	app, _, db := launcherServer(t)
	now := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { return now }
	rev := sealedLauncher(t, app, "l-1", "acme/app")
	rev.Role = launcher.RoleReviewer
	db.saved["l-1"] = rev
	app.Launch.Store = forgetLauncherStore{fakeLaunchers: db, forget: func() { app.forgetSameAccount("Acme/App") }}
	app.heldReviewers(context.Background(), "acme/app")
	if holdKept(app, "acme/app") {
		t.Fatal("an answer read before a forget was kept")
	}
	app.Launch.Store = forgetLauncherStore{fakeLaunchers: db}
	app.heldReviewers(context.Background(), "acme/app")
	if !holdKept(app, "acme/app") {
		t.Fatal("an answer read after the forget wasn't kept")
	}
	// Many forgets never give a generation used before.
	for i := range sameAccountMax + 1 {
		app.forgetSameAccount(fmt.Sprintf("acme/r%d", i))
	}
	app.sameAccount.mu.Lock()
	n, next := app.sameAccount.gen.Len(), app.sameAccount.next
	app.sameAccount.mu.Unlock()
	if n > sameAccountMax || next != sameAccountMax+2 {
		t.Fatalf("gen kept %d, next %d", n, next)
	}
}

// Adding or removing a launcher forgets the kept reviewer-hold answer, and
// a reviewer key made (on any copy) makes a kept hold be read again, so
// the Setup warning follows at once (#2197).
func TestLauncherAddRemoveAndKeyForgetHold(t *testing.T) {
	t.Parallel()
	app, u, db := launcherServer(t)
	now := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { return now }
	db.saved["l-1"] = sealedLauncher(t, app, "l-1", "acme/app")
	keepHold(app, "acme/app", map[string]dispatch.CantApprove{"l-1": dispatch.CantApproveSameAccount})
	if code, b := call(t, "POST", u, sharedToken, `{"repo":"acme/app","kind":"pasted","url":"`+fakeURL+`","secret":"tok-abc","role":"reviewer"}`); code != http.StatusCreated {
		t.Fatalf("add: %d %s", code, b)
	}
	if holdKept(app, "acme/app") {
		t.Fatal("adding a launcher kept the answer")
	}
	keepHold(app, "acme/app", map[string]dispatch.CantApprove{"l-1": dispatch.CantApproveSameAccount})
	if code, b := call(t, "DELETE", u+"/l-1?repo=acme/app", sharedToken, ""); code != http.StatusOK {
		t.Fatalf("remove: %d %s", code, b)
	}
	if holdKept(app, "acme/app") {
		t.Fatal("removing a launcher kept the answer")
	}

	// A kept hold stays while the keys are the same, and is read again
	// once a reviewer key is made.
	keepHold(app, "acme/app", map[string]dispatch.CantApprove{"l-1": dispatch.CantApproveSameAccount})
	if app.heldReviewers(context.Background(), "acme/app")["l-1"] == "" {
		t.Fatal("the kept hold wasn't used")
	}
	if err := app.Issued.Add(agenttoken.Claims{Nonce: "n-new", Repo: "acme/app", Role: agenttoken.RoleReviewer, Issued: now.Unix(), Expires: now.Add(time.Hour).Unix()}, now); err != nil {
		t.Fatal(err)
	}
	if app.heldReviewers(context.Background(), "acme/app")["l-1"] != "" {
		t.Fatal("a reviewer key made didn't lift the kept hold")
	}
	// A builder's key changes nothing.
	keepHold(app, "acme/app", map[string]dispatch.CantApprove{"l-1": dispatch.CantApproveSameAccount})
	if err := app.Issued.Add(agenttoken.Claims{Nonce: "n-b", Repo: "acme/app", Role: agenttoken.RoleBuilder, Issued: now.Unix(), Expires: now.Add(time.Hour).Unix()}, now); err != nil {
		t.Fatal(err)
	}
	if app.heldReviewers(context.Background(), "acme/app")["l-1"] == "" {
		t.Fatal("a builder's key lifted the kept hold")
	}
}

// A read that started with no generation kept for its repository isn't
// kept when the repository was forgotten during it and the generations
// were then emptied at sameAccountMax (#2220); one read after is.
func TestHeldReviewersDropsReadBeforeForgetAndEmpty(t *testing.T) {
	t.Parallel()
	app, _, db := launcherServer(t)
	now := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { return now }
	rev := sealedLauncher(t, app, "l-1", "acme/app")
	rev.Role = launcher.RoleReviewer
	db.saved["l-1"] = rev
	app.Launch.Store = forgetLauncherStore{fakeLaunchers: db, forget: func() {
		app.forgetSameAccount("acme/app")
		for i := range sameAccountMax {
			app.forgetSameAccount(fmt.Sprintf("acme/r%d", i))
		}
		app.sameAccount.mu.Lock()
		_, still := app.sameAccount.gen.Get("acme/app")
		app.sameAccount.mu.Unlock()
		if still {
			t.Error("the generations weren't emptied")
		}
	}}
	app.heldReviewers(context.Background(), "acme/app")
	if holdKept(app, "acme/app") {
		t.Fatal("an answer read before a forget was kept after the generations were emptied")
	}
	app.Launch.Store = forgetLauncherStore{fakeLaunchers: db}
	app.heldReviewers(context.Background(), "acme/app")
	if !holdKept(app, "acme/app") {
		t.Fatal("an answer read after the forget wasn't kept")
	}
}

// #2383: one routine for every role on one account (reviewerKeySite). A
// reviewer run that took its start through start_info before the routine
// gave approval keys was refused; that refusal no longer stops the routine
// starting reviewers, and the next reviewer start gets a key whose
// approval counts and lifts that start's own hold. A run that got a key
// but approved without it holds the routine again until it uses the key.
func TestReviewerKeyLiftsSameAccountHold(t *testing.T) {
	t.Parallel()

	_, app, db := reviewerKeySite(t, "octo", 1)
	ctx, octo := context.Background(), connectorCtx("octo", 1)
	ks := withKeyStates(db)
	// The run of an older reviewer start took it through start_info as
	// octo when there were no approval keys, and was refused.
	old := launcher.Start{ID: "s-00000000a0", Repo: "acme/app", LauncherID: "l-1", Role: launcher.RoleReviewer, Rule: "review", PR: 42,
		At: time.Now().Add(-time.Hour), CalledIn: time.Now().Add(-time.Hour), Result: launcher.ResultSent, MCPLogin: "octo", MCPID: 1}
	ks.addStart(old)
	if ok, err := db.BindStart(ctx, "acme/app", old.ID, lease.AccountHolder(1), ""); !ok || err != nil {
		t.Fatalf("bind: %v %v", ok, err)
	}
	app.Events.Add(events.Event{At: time.Now().Add(-50 * time.Minute), Repo: "acme/app", Kind: events.ApproveRefused, PR: 42, Agent: "octo/rev-" + old.ID, MakerID: 1})
	held := func() map[string]dispatch.CantApprove {
		t.Helper()
		ls := []launcher.Launcher{db.saved["l-1"]}
		starts, err := db.RecentStarts(ctx, "acme/app", time.Now().Add(-dispatch.BudgetWindow))
		if err != nil {
			t.Fatal(err)
		}
		return app.ReviewersCantApprove(ctx, "acme/app", ls, starts)
	}
	// One refused run alone doesn't hold a launcher whose reviewer starts
	// get approval keys, even without the record of who got one (#3202).
	if got := held(); len(got) != 0 {
		t.Fatalf("without the record, one refused run: named %v", got)
	}
	app.Launch.Store = ks
	if got := held(); len(got) != 0 {
		t.Fatalf("a run with no way to get a key holds: named %v", got)
	}

	// The next reviewer start gets a key, recorded with the start.
	key := startInfoAs(t, app, "s-00000000a1").ApprovalKey
	if key == "" || !ks.given[callInKey("acme/app", "s-00000000a1")] {
		t.Fatalf("key %v, recorded %v", key != "", ks.given)
	}
	ks.mu.Lock()
	for i := range ks.starts {
		if ks.starts[i].ID == "s-00000000a1" {
			ks.starts[i].MCPID, ks.starts[i].MCPLogin = 1, "octo" // its call-in, saved in the background
		}
	}
	ks.mu.Unlock()
	// Its run approves through the connector without it first: refused,
	// and since it had a key and the run before it was refused too, that
	// holds the routine.
	if _, err := app.approveAs(octo, "octo/rev-s-00000000a1"); err == nil || err.Error() != errAccountClaimed.Error() {
		t.Fatalf("connector approval of an account that claimed: %v", err)
	}
	if got := held(); got["l-1"] == "" {
		t.Fatalf("a run that had a key and didn't use it: named %v, want l-1", got)
	}
	// With the key, the approval counts and lifts the hold.
	if _, err := app.approveWithKey(octo, "octo/rev-s-00000000a1", key); err != nil {
		t.Fatalf("approval with the key: %v", err)
	}
	if got := held(); len(got) != 0 {
		t.Fatalf("after the key's approval: named %v", got)
	}
}

// #2383: an approval or hand-out made with a reviewer start's approval key
// is recorded as its launcher ("launcher:<id>"): it clears that start's
// hold, and no start of another launcher.
func TestClearsHoldLauncherKey(t *testing.T) {
	t.Parallel()
	st := launcher.Start{ID: "s-00000000a1", LauncherID: "l-1", MCPID: 1}
	for _, c := range []struct {
		holder string
		st     launcher.Start
		want   bool
	}{
		{agenttoken.LauncherParentPrefix + "l-1", st, true},
		{agenttoken.LauncherParentPrefix + "l-2", st, false},
		{agenttoken.LauncherParentPrefix, launcher.Start{ID: "s-00000000a1"}, false},
		{agenttoken.LauncherParentPrefix + "l-1", launcher.Start{ID: "s-00000000a1", LauncherID: "l-1x"}, false},
	} {
		if got := clearsHold(c.holder, "", c.st.MCPID, c.st); got != c.want {
			t.Errorf("clearsHold(%q, %+v) = %v, want %v", c.holder, c.st, got, c.want)
		}
	}
}
