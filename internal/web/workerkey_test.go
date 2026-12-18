package web

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/mergerule"
	"github.com/mergepace/mergepace/internal/settings"
)

// #465: worker keys only get start keys; start keys serve one start and
// one role.
func TestWorkerAndStartKeys(t *testing.T) {
	t.Parallel()

	srv, app, h, _ := signedInMergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	now := time.Now()
	app.Now = func() time.Time { return now }
	mk := func(role string) (string, agenttoken.Claims) {
		tok, c, err := app.Tokens.MakeWorker([]string{"acme/app"}, role, "rev", 5, now)
		if err != nil {
			t.Fatal(err)
		}
		if err := app.Issued.Add(c, now); err != nil {
			t.Fatal(err)
		}
		return tok, c
	}
	builder, bc := mk(agenttoken.RoleBuilder)
	reviewer, _ := mk(agenttoken.RoleReviewer)
	h.mu.Lock()
	h.perm = "write"
	h.mu.Unlock()
	forgetPerms(app)

	// A worker key can't be used as an agent's key.
	if code, out := post(t, srv.URL+"/api/v1/can-merge", builder, `{"repo":"acme/app","pr":42}`); code != http.StatusForbidden || !strings.Contains(out["error"].(string), "mergepace work") {
		t.Fatalf("access key on can-merge: %d %v", code, out)
	}
	startKey := func(tok, repo string) (int, map[string]any) {
		return post(t, srv.URL+"/api/v1/work/start-key", tok, `{"repo":"`+repo+`"}`)
	}
	if code, _ := startKey(builder, "acme/other"); code != http.StatusNotFound {
		t.Fatalf("start key for a repository outside the access key: %d", code)
	}
	code, out := startKey(builder, "acme/app")
	if code != http.StatusOK || out["role"] != "builder" || !strings.HasPrefix(out["start_id"].(string), "s-") {
		t.Fatalf("builder start key: %d %v", code, out)
	}
	bStart := out["token"].(string)
	_, out = startKey(reviewer, "acme/app")
	rStart := out["token"].(string)

	// Roles: a builder's start key can't approve; a reviewer's can't take tasks.
	if code, out := post(t, srv.URL+"/api/v1/approve", bStart, `{"repo":"acme/app","pr":42,"agent":"b-x","head":"abc123"}`); code != http.StatusForbidden || !strings.Contains(out["error"].(string), "builder's start key") {
		t.Fatalf("builder start key approving: %d %v", code, out)
	}
	for _, path := range []string{"/api/v1/next", "/api/v1/claim"} {
		if code, out := post(t, srv.URL+path, rStart, `{"repo":"acme/app","agent":"r-x","task":"#1","paths":["a.go"]}`); code != http.StatusForbidden || !strings.Contains(out["error"].(string), "reviewer's start key") {
			t.Fatalf("reviewer start key on %s: %d %v", path, code, out)
		}
	}
	// A start key works as the agent's key on its repository.
	if code, out := post(t, srv.URL+"/api/v1/can-merge", rStart, `{"repo":"acme/app","pr":42}`); code != http.StatusOK {
		t.Fatalf("reviewer start key on can-merge: %d %v", code, out)
	}
	// An access key can't ask for start keys.
	plain, pc, _ := app.Tokens.MakeBy("acme/app", "rev", 5, now)
	app.Issued.Add(pc, now)
	if code, _ := startKey(plain, "acme/app"); code != http.StatusForbidden {
		t.Fatalf("access key asking for a start key: %d", code)
	}

	// The maker loses write: no more start keys.
	h.mu.Lock()
	h.perm = "read"
	h.mu.Unlock()
	forgetPerms(app)
	if code, _ := startKey(builder, "acme/app"); code != http.StatusForbidden {
		t.Fatalf("start key after the maker lost write: %d", code)
	}
	h.mu.Lock()
	h.perm = "write"
	h.mu.Unlock()
	forgetPerms(app)

	// Cancelling the worker key stops its start keys; start keys end after 3 hours.
	if _, err := app.Issued.Cancel(bc.Nonce, "rev", now); err != nil {
		t.Fatal(err)
	}
	if code, _ := post(t, srv.URL+"/api/v1/can-merge", bStart, `{"repo":"acme/app","pr":42}`); code != http.StatusUnauthorized {
		t.Fatalf("start key of a cancelled access key: %d", code)
	}
	now = now.Add(agenttoken.StartLifetime)
	if code, _ := post(t, srv.URL+"/api/v1/can-merge", rStart, `{"repo":"acme/app","pr":42}`); code != http.StatusUnauthorized {
		t.Fatalf("start key after 3 hours: %d", code)
	}
}

// #465, #1062: a start key outlives the claims its run gives back, so the
// run can take its next task; it ends when its worker ends the start, or
// itself (a start key from CI sign-in), never another start's key.
func TestStartKeyEndsWithItsStart(t *testing.T) {
	t.Parallel()

	srv, app, h, _ := signedInMergeSite(t)
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	now := time.Now()
	app.Now = func() time.Time { return now }
	wtok, w, _ := app.Tokens.MakeWorker([]string{"acme/app"}, agenttoken.RoleBuilder, "rev", 5, now)
	app.Issued.Add(w, now)
	h.mu.Lock()
	h.perm = "write"
	h.mu.Unlock()
	forgetPerms(app)
	startKey := func() (string, string) {
		t.Helper()
		_, out := post(t, srv.URL+"/api/v1/work/start-key", wtok, `{"repo":"acme/app"}`)
		st, ok := out["token"].(string)
		id, _ := out["start_id"].(string)
		if !ok || id == "" {
			t.Fatalf("start key: %v", out)
		}
		return st, id
	}
	st, id := startKey()
	for _, task := range []string{"#9", "#10"} {
		code, out := post(t, srv.URL+"/api/v1/claim", st, `{"repo":"acme/app","agent":"b-`+id+`","task":"`+task+`","paths":["x.go"]}`)
		if code != http.StatusOK {
			t.Fatalf("claim %s after giving one back: %d %v", task, code, out)
		}
		lease := out["lease"].(map[string]any)["id"].(string)
		if code, out := post(t, srv.URL+"/api/v1/release", st, `{"lease_id":"`+lease+`"}`); code != http.StatusOK {
			t.Fatalf("release: %d %v", code, out)
		}
	}
	if code, _ := post(t, srv.URL+"/api/v1/can-merge", st, `{"repo":"acme/app","pr":42}`); code == http.StatusUnauthorized {
		t.Fatal("the start key ended when its claim was given back")
	}
	// Its worker ends it.
	if code, out := post(t, srv.URL+"/api/v1/work/end", wtok, `{"token":"`+st+`"}`); code != http.StatusOK {
		t.Fatalf("work/end: %d %v", code, out)
	}
	if code, _ := post(t, srv.URL+"/api/v1/can-merge", st, `{"repo":"acme/app","pr":42}`); code != http.StatusUnauthorized {
		t.Fatalf("start key after its worker ended it: %d", code)
	}
	// A start key ends itself, but not another start's key.
	a, _ := startKey()
	b, _ := startKey()
	if code, out := post(t, srv.URL+"/api/v1/work/end", a, `{"token":"`+b+`"}`); code != http.StatusOK {
		t.Fatalf("work/end of another start key: %d %v", code, out)
	}
	if code, _ := post(t, srv.URL+"/api/v1/can-merge", b, `{"repo":"acme/app","pr":42}`); code == http.StatusUnauthorized {
		t.Fatal("a start key ended another start's key")
	}
	if code, out := post(t, srv.URL+"/api/v1/work/end", a, `{"token":"`+a+`"}`); code != http.StatusOK {
		t.Fatalf("work/end of itself: %d %v", code, out)
	}
	if code, _ := post(t, srv.URL+"/api/v1/can-merge", a, `{"repo":"acme/app","pr":42}`); code != http.StatusUnauthorized {
		t.Fatalf("start key after ending itself: %d", code)
	}
}

// #465: one reviewer worker key counts as one reviewer however many starts
// approve; a solo owner's second worker key counts by default.
func TestWorkerKeyApprovalsCountPerWorkerKey(t *testing.T) {
	t.Parallel()

	srv, app, h, _ := signedInMergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	p := mergerule.Policy{Default: mergerule.Outcome{Kind: mergerule.ReviewerAgent, Reviewers: 2}}
	st := settings.From("acme/app", app.Settings.Base)
	st.Merge, st.UpdatedAt = &p, time.Now()
	if err := app.Settings.Set(st); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	h.perm = "write"
	h.mu.Unlock()
	forgetPerms(app)
	now := time.Now()
	worker := func() string {
		tok, c, _ := app.Tokens.MakeWorker([]string{"acme/app"}, agenttoken.RoleReviewer, "rev", 5, now)
		app.Issued.Add(c, now)
		return tok
	}
	startKey := func(w string) string {
		_, out := post(t, srv.URL+"/api/v1/work/start-key", w, `{"repo":"acme/app"}`)
		return out["token"].(string)
	}
	approve := func(key, agent string) {
		if code, out := post(t, srv.URL+"/api/v1/approve", key, `{"repo":"acme/app","pr":42,"agent":"`+agent+`","head":"abc123"}`); code != http.StatusOK {
			t.Fatalf("approve as %s: %d %v", agent, code, out)
		}
	}
	ask := func() map[string]any { app.forgetPR("acme/app", 42); _, out := canMerge(t, srv.URL, 42); return out }
	w1 := worker()
	approve(startKey(w1), "reviewer-a")
	approve(startKey(w1), "reviewer-b")
	if out := ask(); out["allowed"] != false {
		t.Fatalf("two starts of one access key counted as two reviewers: %v", out)
	}
	// The same person's second reviewer worker key counts (keys, not people).
	approve(startKey(worker()), "reviewer-c")
	if out := ask(); out["allowed"] != true {
		t.Fatalf("a solo owner's second access key didn't count: %v", out)
	}
}

// #465: a start key holds only its own claims.
func TestStartKeysDontShareClaims(t *testing.T) {
	t.Parallel()

	srv, app, h, _ := signedInMergeSite(t)
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	h.mu.Lock()
	h.perm = "write"
	h.mu.Unlock()
	forgetPerms(app)
	now := time.Now()
	wtok, w, _ := app.Tokens.MakeWorker([]string{"acme/app"}, agenttoken.RoleBuilder, "rev", 5, now)
	app.Issued.Add(w, now)
	key := func() string {
		_, out := post(t, srv.URL+"/api/v1/work/start-key", wtok, `{"repo":"acme/app"}`)
		return out["token"].(string)
	}
	a, b := key(), key()
	_, out := post(t, srv.URL+"/api/v1/claim", a, `{"repo":"acme/app","agent":"b-1","task":"#9","paths":["x.go"]}`)
	lease := out["lease"].(map[string]any)["id"].(string)
	if code, _ := post(t, srv.URL+"/api/v1/release", b, `{"lease_id":"`+lease+`"}`); code != http.StatusNotFound {
		t.Fatalf("another start released the claim: %d", code)
	}
	// At most MaxLiveStarts start keys at once for one worker key.
	for i := 2; i < agenttoken.MaxLiveStarts; i++ {
		key()
	}
	if code, _ := post(t, srv.URL+"/api/v1/work/start-key", wtok, `{"repo":"acme/app"}`); code != http.StatusTooManyRequests {
		t.Fatalf("start key over the limit: %d", code)
	}
}

// #1642: a worker key can't make a start key carrying another run's start
// ID: Mergepace picks the ID, so the key can't read that start's
// start_info, report usage for it or call in as it. A sent start_id is
// ignored, not refused, so older workers keep working.
func TestStartKeyIgnoresASentStartID(t *testing.T) {
	t.Parallel()

	app, srv, db := workHubServer(t)
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	now := time.Now()
	app.Now = func() time.Time { return now }
	fu := &fakeUsage{ids: map[string]bool{}}
	app.Usage = fu
	calls := handledCallIns(app)
	owner, _ := worker(t, app, "builder")
	attacker, _ := worker(t, app, "builder")
	startKey := func(body string) (string, string) {
		t.Helper()
		code, out := post(t, srv.URL+"/api/v1/work/start-key", attacker, body)
		tok, _ := out["token"].(string)
		id, _ := out["start_id"].(string)
		if code != http.StatusOK || tok == "" || !validStartID(id) {
			t.Fatalf("start key %s: %d %v", body, code, out)
		}
		return tok, id
	}

	// The victim's start, offered and answered to the owner's worker key.
	const victim = "s-0000dead01"
	req := record(t, db, victim, "builder", now)
	got := waitFor(srv.URL+"/api/v1/work/wait?tiers=standard", owner)
	kind := workerKind{app}
	waitUntil(t, "a worker to be waiting", func() bool { return kind.Available("acme/app", "builder", "standard") })
	go kind.Start(context.Background(), launcher.Launcher{Tier: "standard"}, "", req)
	if offer := (<-got)["start"].(map[string]any); offer["start_id"] != victim {
		t.Fatalf("offer %v", offer)
	}

	// The attacker sends the victim's ID: it gets a key for a new start.
	tok, id := startKey(`{"repo":"acme/app","start_id":"` + victim + `"}`)
	if id == victim {
		t.Fatal("a sent start_id of another worker key's start was used")
	}
	// With it, the victim's start_info is refused.
	if code, out := getJSON(t, srv.URL+"/api/v1/starts/"+victim, tok); code == http.StatusOK {
		t.Fatalf("start_info of the victim's start: %d %v", code, out)
	}
	// Its usage report doesn't land on the victim's start.
	body := `{"repo":"acme/app","report_id":"r-1","start_id":"` + victim + `","kind":"final","end":"done","tokens":{"read":1}}`
	if code, out := post(t, srv.URL+"/api/v1/usage", tok, body); code != http.StatusForbidden {
		t.Fatalf("usage for the victim's start: %d %v", code, out)
	}
	for _, r := range fu.got {
		if r.StartID == victim {
			t.Fatalf("a report landed on the victim's start: %+v", r)
		}
	}
	// Its call-in is its own start's, never the victim's.
	post(t, srv.URL+"/api/v1/next", tok, `{"repo":"acme/app","agent":"b-`+id+`"}`)
	waitCallIn(t, calls, "acme/app "+id)
	if !db.start(victim).CalledIn.IsZero() {
		t.Fatal("the attacker's call-in landed on the victim's start")
	}

	// Another worker's self-made start ID (no start recorded) also gets
	// a new ID, and so does a malformed one; no start_id still works.
	if _, id := startKey(`{"repo":"acme/app","start_id":"s-0000beef02"}`); id == "s-0000beef02" {
		t.Fatal("a sent self-made start_id was used")
	}
	if _, id := startKey(`{"repo":"acme/app","start_id":"nope"}`); id == "nope" {
		t.Fatal("a malformed start_id was used")
	}
	startKey(`{"repo":"acme/app"}`)
}
