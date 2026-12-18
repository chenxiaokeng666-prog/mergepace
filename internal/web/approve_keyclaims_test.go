package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/approvals"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/mergerule"
	"github.com/mergepace/mergepace/internal/settings"
	"github.com/mergepace/mergepace/internal/store"
)

// holdClaims adds keys to app's key list, as making them on the Agents tab
// does: an approval through a key the list doesn't hold doesn't count.
func holdClaims(t *testing.T, app *Server, cs ...agenttoken.Claims) {
	t.Helper()
	for _, c := range cs {
		if err := app.Issued.Add(c, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
}

// holdKeys adds working keys with these nonces to app's key list.
func holdKeys(t *testing.T, app *Server, nonces ...string) {
	t.Helper()
	now := time.Now()
	for _, n := range nonces {
		holdClaims(t, app, agenttoken.Claims{Repo: "acme/app", Nonce: n, Issued: now.Unix(), Expires: now.Add(time.Hour).Unix()})
	}
}

// #1657: an approval through an access key counts only while the key
// works. Cancelled, expired and unreadable keys' approvals don't count;
// the server-wide access key and a CI launcher aren't keys on the list, so
// theirs are checked as before.
func TestApprovalsNeedTheirKeyWorking(t *testing.T) {
	t.Parallel()

	_, app, _ := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	now := time.Now()
	app.Now = func() time.Time { return now }
	// The CI launcher its approval came through still exists (#1704).
	app.Launch.Store = &fakeLaunchers{saved: map[string]launcher.Launcher{"l-1": {ID: "l-1", Repo: "acme/app"}}}
	key := func(nonce string, lasts time.Duration) agenttoken.Claims {
		return agenttoken.Claims{Repo: "acme/app", Nonce: nonce, Issued: now.Unix(), Expires: now.Add(lasts).Unix()}
	}
	holdClaims(t, app, key("live", 3*time.Hour), key("cancelled", 3*time.Hour), key("expired", time.Hour), key("by-id", 3*time.Hour))
	if _, err := app.Issued.Cancel("cancelled", "admin", now); err != nil {
		t.Fatal(err)
	}
	for _, a := range []approvals.Approval{
		{Agent: "live", TokenNonce: "live"},
		{Agent: "cancelled", TokenNonce: "cancelled"},
		{Agent: "expired", TokenNonce: "expired"},
		{Agent: "unknown", TokenNonce: "unknown"}, // not on the list: can't be read
		{Agent: "rev/by-id", TokenNonce: "by-id", MakerID: 5},
		{Agent: "shared", TokenNonce: approvals.SharedToken},
		{Agent: "ci", TokenNonce: agenttoken.CIParentPrefix + "l-1"},
		{Agent: "octo/session", MakerID: 1},
	} {
		a.Repo, a.PR, a.SHA, a.At = "acme/app", 42, "abc123", now
		app.Approvals.Add(a)
	}
	counted := func() string {
		var got []string
		app.mergepaceApprovalsOn(context.Background(), "acme/app", 42, "abc123", nil, everyoneWrites, nil, func(a approvals.Approval) bool {
			got = append(got, a.Agent)
			return false
		})
		sort.Strings(got)
		return strings.Join(got, ",")
	}
	if got := counted(); got != "ci,expired,live,octo/session,rev/by-id,shared" {
		t.Fatalf("before expiry: %s", got)
	}
	now = now.Add(2 * time.Hour) // "expired" has expired now
	if got := counted(); got != "ci,live,octo/session,rev/by-id,shared" {
		t.Fatalf("after expiry: %s", got)
	}
	if _, err := app.Issued.Cancel("by-id", "admin", now); err != nil {
		t.Fatal(err)
	}
	if got := counted(); got != "ci,live,octo/session,shared" {
		t.Fatalf("after cancelling a key with a maker: %s", got)
	}

	// The key list can't be read (the database is down, the key not held
	// here): its approval doesn't count (fail closed).
	app.Issued = &agenttoken.Registry{}
	if err := app.Issued.UseBackend(context.Background(), &downKeys{sharedKeys{rows: map[string]agenttoken.Issued{}}}, now); err != nil {
		t.Fatal(err)
	}
	if got := counted(); got != "ci,octo/session,shared" {
		t.Fatalf("with the key list unreadable: %s", got)
	}
}

// #1657: an access key's approval stops counting at merge time once an
// admin cancels the key.
func TestApprovalStopsCountingWhenKeyCancelled(t *testing.T) {
	t.Parallel()

	srv, app, _ := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	tok, c, _ := listed(t, app)(app.Tokens.MakeBy("acme/app", "rev", 5, time.Now()))
	holdClaims(t, app, c)
	p := mergerule.Policy{Default: mergerule.Outcome{Kind: mergerule.ReviewerAgent}}
	st := settings.From("acme/app", app.Settings.Base)
	st.Merge, st.UpdatedAt = &p, time.Now()
	if err := app.Settings.Set(st); err != nil {
		t.Fatal(err)
	}
	if code, out := post(t, srv.URL+"/api/v1/approve", tok, `{"repo":"acme/app","pr":42,"agent":"reviewer","head":"abc123"}`); code != http.StatusOK {
		t.Fatalf("approving: %d %v", code, out)
	}
	ask := func() map[string]any { app.forgetPR("acme/app", 42); _, out := canMerge(t, srv.URL, 42); return out }
	if out := ask(); out["allowed"] != true {
		t.Fatalf("with the key working: %v", out)
	}
	if _, err := app.Issued.Cancel(c.Nonce, "admin", time.Now()); err != nil {
		t.Fatal(err)
	}
	app.forgetMerge("acme/app")
	if out := ask(); out["allowed"] != false {
		t.Fatalf("the approval still counts after its key was cancelled: %v", out)
	}
}

// #1704: an approval through a CI launcher (bound to "ci:<launcher>",
// sign-in off) counts only while that launcher exists in the repository:
// removed, or the launchers unreadable, it stops counting, as a cancelled
// key's approvals do. A launcher with the same ID in another repository
// doesn't keep it counting.
func TestApprovalThroughRemovedLauncherStopsCounting(t *testing.T) {
	t.Parallel()

	_, app, _ := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	now := time.Now()
	app.Now = func() time.Time { return now }
	db := &fakeLaunchers{saved: map[string]launcher.Launcher{
		"l-1": {ID: "l-1", Repo: "acme/app"},
		"l-2": {ID: "l-2", Repo: "acme/app"},
	}}
	app.Launch.Store = db
	for _, a := range []approvals.Approval{
		{Agent: "ci-1", TokenNonce: agenttoken.CIParentPrefix + "l-1"},
		{Agent: "ci-2", TokenNonce: agenttoken.CIParentPrefix + "l-2"},
		{Agent: "octo/session", MakerID: 1},
	} {
		a.Repo, a.PR, a.SHA, a.At = "acme/app", 42, "abc123", now
		app.Approvals.Add(a)
	}
	counted := func() string {
		var got []string
		app.mergepaceApprovalsOn(context.Background(), "acme/app", 42, "abc123", nil, everyoneWrites, nil, func(a approvals.Approval) bool {
			got = append(got, a.Agent)
			return false
		})
		sort.Strings(got)
		return strings.Join(got, ",")
	}
	if got := counted(); got != "ci-1,ci-2,octo/session" {
		t.Fatalf("both launchers there: %s", got)
	}
	if found, err := db.DeleteLauncher(context.Background(), "acme/app", "l-1"); err != nil || !found {
		t.Fatalf("removing l-1: %v %v", found, err)
	}
	if got := counted(); got != "ci-2,octo/session" {
		t.Fatalf("after l-1 was removed: %s", got)
	}
	// l-2 moved to another repository: not this one's launcher.
	db.mu.Lock()
	db.saved["l-2"] = launcher.Launcher{ID: "l-2", Repo: "acme/other"}
	db.mu.Unlock()
	if got := counted(); got != "octo/session" {
		t.Fatalf("with l-2 only in another repository: %s", got)
	}
	// The launchers can't be read: none through a launcher counts.
	db.mu.Lock()
	db.saved["l-2"] = launcher.Launcher{ID: "l-2", Repo: "acme/app"}
	db.down = true
	db.mu.Unlock()
	if got := counted(); got != "octo/session" {
		t.Fatalf("with the launchers unreadable: %s", got)
	}
	db.mu.Lock()
	db.down = false
	db.mu.Unlock()
	if got := counted(); got != "ci-2,octo/session" {
		t.Fatalf("readable again: %s", got)
	}
	// Without the launcher store there are no launchers.
	app.Launch.Store = nil
	if got := counted(); got != "octo/session" {
		t.Fatalf("without the launcher store: %s", got)
	}
}

// #2205, item 2: approvalKeys reads the keys behind approvals through
// more than agenttoken.MaxGetMany keys in chunks, so every one is found
// and none is said to be unreadable.
func TestApprovalKeysReadManyInChunks(t *testing.T) {
	t.Parallel()

	now := time.Now()
	db := &sharedKeys{rows: map[string]agenttoken.Issued{}}
	var list []approvals.Approval
	n := 2*agenttoken.MaxGetMany + 1
	for i := range n {
		nonce := fmt.Sprintf("key-%03d", i)
		db.rows[nonce] = agenttoken.Issued{Nonce: nonce, Repo: "acme/app", By: "rev", Issued: now, Expires: now.Add(time.Hour)}
		a := approvals.Approval{Agent: fmt.Sprintf("rev/r%d", i), TokenNonce: nonce, MakerID: 5, Repo: "acme/app", PR: 42, SHA: "abc123", At: now}
		if i%2 == 0 {
			a.Agent, a.MakerID = fmt.Sprintf("r%d", i), 0 // made before makers' IDs were kept
		}
		list = append(list, a)
	}
	s := &Server{Issued: &agenttoken.Registry{}}
	if err := s.Issued.UseBackend(context.Background(), db, now); err != nil {
		t.Fatal(err)
	}
	keys, err := s.approvalKeys(context.Background(), list)
	if err != nil || len(keys) != n {
		t.Fatalf("%d approvals through as many keys: %d keys, %v; want all and no error", n, len(keys), err)
	}
}

// #2205, item 3: approvalLaunchers reads the launchers behind approvals
// through more than store.MaxLauncherIDs launchers in chunks, so none is
// left out only because there were many.
func TestApprovalLaunchersReadManyInChunks(t *testing.T) {
	t.Parallel()

	now := time.Now()
	saved := map[string]launcher.Launcher{}
	var list []approvals.Approval
	n := store.MaxLauncherIDs + 1
	for i := range n {
		id := fmt.Sprintf("l-%012x", i)
		saved[id] = launcher.Launcher{ID: id, Repo: "acme/app"}
		list = append(list, approvals.Approval{Agent: fmt.Sprintf("ci-%d", i), TokenNonce: agenttoken.CIParentPrefix + id, Repo: "acme/app", PR: 42, SHA: "abc123", At: now})
	}
	db := &cappedLaunchers{fakeLaunchers: &fakeLaunchers{saved: saved}}
	s := &Server{}
	s.Launch.Store = db
	have, err := s.approvalLaunchers(context.Background(), "acme/app", list)
	if err != nil || len(have) != n || db.byID != 2 {
		t.Fatalf("%d approvals through as many launchers: %d found in %d reads, %v; want all in 2 and no error", n, len(have), db.byID, err)
	}
}

// #1704: approvalKeys tells a key it couldn't read (agenttoken.ErrKeysUnread)
// from one that doesn't exist (no error). Either way the key is left out,
// so its approval doesn't count (fail closed).
func TestApprovalKeysTellUnreadFromMissing(t *testing.T) {
	t.Parallel()

	now := time.Now()
	list := []approvals.Approval{
		{Agent: "old", TokenNonce: "old-key"},                 // made before makers' IDs were kept
		{Agent: "rev/new", TokenNonce: "new-key", MakerID: 5}, // with a maker ID
	}
	for i := range list {
		list[i].Repo, list[i].PR, list[i].SHA, list[i].At = "acme/app", 42, "abc123", now
	}
	// The key list is readable and has neither key: not found, no error.
	up := &Server{Issued: &agenttoken.Registry{}}
	if err := up.Issued.UseBackend(context.Background(), &sharedKeys{rows: map[string]agenttoken.Issued{}}, now); err != nil {
		t.Fatal(err)
	}
	if keys, err := up.approvalKeys(context.Background(), list); err != nil || len(keys) != 0 {
		t.Fatalf("readable: %+v, %v; want no keys and no error", keys, err)
	}
	// The database is down: the same keys left out, with the error.
	down := &Server{Issued: &agenttoken.Registry{}}
	if err := down.Issued.UseBackend(context.Background(), &downKeys{sharedKeys{rows: map[string]agenttoken.Issued{}}}, now); err != nil {
		t.Fatal(err)
	}
	keys, err := down.approvalKeys(context.Background(), list)
	if !errors.Is(err, agenttoken.ErrKeysUnread) || len(keys) != 0 {
		t.Fatalf("unreadable: %+v, %v; want no keys and ErrKeysUnread", keys, err)
	}
	if strings.Contains(err.Error(), "old-key") || strings.Contains(err.Error(), "new-key") {
		t.Fatalf("the error names a key: %v", err)
	}
	// Each batch alone says so too.
	for _, one := range list {
		if _, err := down.approvalKeys(context.Background(), []approvals.Approval{one}); !errors.Is(err, agenttoken.ErrKeysUnread) {
			t.Fatalf("unreadable %s alone: %v", one.Agent, err)
		}
	}
}

// #1719: approvals counted at merge check the key maker's write access as
// a write does (makerMayWrite): while GitHub can't answer, a kept answer
// counts for at most permTTL, not the hour reads get.
func TestMergeApprovalMakerCheckFailsClosed(t *testing.T) {
	t.Parallel()

	_, app, h, _ := signedInMergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	start := time.Now()
	now := start
	app.Now = func() time.Time { return now }
	holdClaims(t, app, agenttoken.Claims{Repo: "acme/app", Nonce: "rev-key", By: "rev", ID: 5, Issued: now.Unix(), Expires: now.Add(3 * time.Hour).Unix()})
	app.Approvals.Add(approvals.Approval{Agent: "rev/reviewer", TokenNonce: "rev-key", MakerID: 5, Repo: "acme/app", PR: 42, SHA: "abc123", At: now})
	h.mu.Lock()
	h.perm = "write"
	h.mu.Unlock()
	forgetPerms(app)
	counts := func() bool {
		n := 0
		app.mergepaceApprovalsOn(context.Background(), "acme/app", 42, "abc123", nil, everyoneWrites, nil, func(approvals.Approval) bool {
			n++
			return false
		})
		return n == 1
	}
	if !counts() {
		t.Fatal("maker with write: the approval doesn't count")
	}
	// GitHub can't answer from now on.
	h.mu.Lock()
	h.badPerm = "rev"
	h.mu.Unlock()
	now = start.Add(time.Minute)
	if !counts() {
		t.Fatal("answer kept 1 minute, GitHub down: the approval doesn't count")
	}
	now = start.Add(10 * time.Minute)
	if counts() {
		t.Fatal("answer kept 10 minutes, GitHub down: the approval still counts")
	}
}
