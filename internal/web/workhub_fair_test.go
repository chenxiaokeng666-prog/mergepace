package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/orglimits"
)

// fillCopy fills the copy's waiting slots with waits of org's repositories
// (8 slots each, 12 a repository, under waitersPerRepo), as open waits that
// may be bumped when bumpable.
func fillCopy(h *workHub, org string, slots int, bumpable bool) []*waiter {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.init()
	var ws []*waiter
	for i := 0; slots > 0; i++ {
		n := min(8, slots)
		slots -= n
		w := &waiter{key: agenttoken.Claims{Nonce: fmt.Sprintf("%s-%d", org, i)},
			repos: map[string]bool{fmt.Sprintf("%s/r%d", org, i/12): true}, slots: n, got: make(chan *offer, n)}
		if bumpable {
			w.bump = make(chan struct{})
		}
		h.add(w)
		ws = append(ws, w)
	}
	return ws
}

// raiseBigCap lets the organization big have up to 1,000,000 waiting
// slots (org_limits orgs), as a server that serves one large organization
// sets it; the others keep the default.
func raiseBigCap(app *Server) {
	l := orglimits.From(config.OrgLimits{Orgs: map[string]config.OrgCaps{"big": {WaitingSlots: new(1000000)}}})
	app.limits().caps = &l
}

func orgWorker(t *testing.T, app *Server, repo string) string {
	t.Helper()
	tok, c, err := app.Tokens.MakeWorker([]string{repo}, "builder", "", 0, app.Now())
	if err != nil {
		t.Fatal(err)
	}
	app.Issued.Add(c, app.Now())
	return tok
}

// #722, the simulator's case for waits: one organization's 5,000 workers
// (two slots each) fill the copy; ten small organizations still get their
// waits, each in place of a wait of the large one, and the large one's
// next wait is refused with 429 and Retry-After, naming only it.
func TestFullCopyKeepsAFairShareForEachOrganization(t *testing.T) {
	t.Parallel()

	app, srv, _ := workHubServer(t)
	raiseBigCap(app)
	app.WaitLength = 2 * time.Second
	h := &app.hub
	big := fillCopy(h, "big", waitersMax, true)
	for i := range 10 {
		org := fmt.Sprintf("small-%d", i)
		go waitBG(srv.URL+"/api/v1/work/wait?slots=2", orgWorker(t, app, org+"/app"))
		waitUntil(t, "the waits", func() bool {
			h.mu.Lock()
			defer h.mu.Unlock()
			return h.slotsPerOrg[org] == 2
		})
	}
	bumped := 0
	h.mu.Lock()
	for _, w := range big {
		if w.bumpedFor != "" {
			bumped++
			if w.bumpedFor != "big" || !w.ended {
				t.Errorf("bumped for %q, ended %v", w.bumpedFor, w.ended)
			}
			select {
			case <-w.bump:
			default:
				t.Error("a bumped wait wasn't told")
			}
		}
	}
	all, bigSlots := h.slotsAll, h.slotsPerOrg["big"]
	h.mu.Unlock()
	// Ten waits of 2 slots take the place of three of 8 (20 slots).
	if bumped != 3 || all != waitersMax-24+20 || bigSlots != waitersMax-24 {
		t.Fatalf("%d of the large organization's waits ended, want 3; all %d, big %d", bumped, all, bigSlots)
	}
	// Top the copy up again: the large organization is over its share.
	fillCopy(h, "big2", 4, true)
	tok := orgWorker(t, app, "Big/app")
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/work/wait", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") != "60" {
		t.Fatalf("the large organization over its share: %d, Retry-After %q", resp.StatusCode, resp.Header.Get("Retry-After"))
	}
	st, out := getJSON(t, srv.URL+"/api/v1/work/wait", tok)
	msg := fmt.Sprint(out["error"])
	if st != http.StatusTooManyRequests || !strings.Contains(msg, "Big's agents already have their share") || strings.Contains(msg, "big2") || strings.Contains(msg, "small") {
		t.Fatalf("refusal: %d %q", st, msg)
	}
}

// A wait the copy ends to make room is answered 429 with Retry-After, so
// its worker asks again later, and the wait that needed the room gets in.
func TestBumpedWaitIsAnswered429(t *testing.T) {
	t.Parallel()

	app, srv, _ := workHubServer(t)
	raiseBigCap(app)
	app.WaitLength = time.Second
	h := &app.hub
	fillCopy(h, "big", waitersMax-1, false) // none of these can end
	bigTok := orgWorker(t, app, "big/app")
	got := make(chan *http.Response, 1)
	go func() {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/work/wait", nil)
		req.Header.Set("Authorization", "Bearer "+bigTok)
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			resp.Body.Close()
		}
		got <- resp
	}()
	waitUntil(t, "the waits", func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.slotsAll == waitersMax
	})
	smallTok := orgWorker(t, app, "small/app")
	small := make(chan int, 1)
	go func() {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/work/wait", nil)
		req.Header.Set("Authorization", "Bearer "+smallTok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			small <- 0
			return
		}
		resp.Body.Close()
		small <- resp.StatusCode
	}()
	select {
	case resp := <-got:
		if resp == nil || resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") != "60" {
			t.Fatalf("the bumped wait answered %v", resp)
		}
	case <-time.After(time.Minute):
		t.Fatal("the large organization's open wait wasn't ended")
	}
	waitUntil(t, "the waits", func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.slotsPerOrg["small"] == 1
	})
	if st := <-small; st != http.StatusOK {
		t.Fatalf("the small organization's wait: %d", st)
	}
}

// With no wait that can end (each is being given work, or keeps starts),
// the copy stays full and says so, naming nobody.
func TestFullCopyWithNothingToEndRefuses(t *testing.T) {
	t.Parallel()

	app, srv, _ := workHubServer(t)
	raiseBigCap(app)
	h := &app.hub
	big := fillCopy(h, "big", waitersMax, true)
	h.mu.Lock()
	for _, w := range big {
		w.taken = 1
		h.reindex(w)
	}
	h.mu.Unlock()
	st, out := getJSON(t, srv.URL+"/api/v1/work/wait", orgWorker(t, app, "small/app"))
	msg := fmt.Sprint(out["error"])
	if st != http.StatusTooManyRequests || strings.Contains(msg, "big") || !strings.Contains(msg, "as many waiting workers as it can") {
		t.Fatalf("full copy, nothing to end: %d %q", st, msg)
	}
	h.mu.Lock()
	all := h.slotsAll
	h.mu.Unlock()
	if all != waitersMax {
		t.Fatalf("%d slots waiting, want %d: a wait being given work ended", all, waitersMax)
	}
}

// Below the copy's limit, nothing is shared out: one organization may use
// all of it.
func TestFairShare(t *testing.T) {
	t.Parallel()
	for orgs, want := range map[int]int{0: waitersMax, 1: waitersMax, 2: waitersMax / 2, 11: waitersMax / 11, 2 * waitersMax: 1} {
		if got := fairShare(orgs); got != want {
			t.Errorf("fairShare(%d) = %d, want %d", orgs, got, want)
		}
	}
	app, srv, _ := workHubServer(t)
	raiseBigCap(app)
	fillCopy(&app.hub, "big", waitersMax-1, true)
	if st, out := getJSON(t, srv.URL+"/api/v1/work/wait", orgWorker(t, app, "big/app")); st != http.StatusOK {
		t.Fatalf("the last slot for the only organization: %d %v", st, out)
	}
}

// endableLen is how many waits the index of endable waits holds, each
// counted once per organization (h.mu held).
func endableLen(h *workHub) int {
	n := 0
	for _, l := range h.endable {
		n += l.Len()
	}
	return n
}

// With the copy full, a wait of an organization under its share ends the
// newest endable wait of the organization most over its share; waits that
// took an offer or keep starts are never ended; the index is empty once
// every wait is gone.
func TestHubMakeRoomEndsNewestEndableWait(t *testing.T) {
	t.Parallel()

	var h workHub
	big := fillCopy(&h, "big", waitersMax/2, true)
	mid := fillCopy(&h, "mid", waitersMax/2, true)
	h.mu.Lock()
	defer h.mu.Unlock()
	// The newest two of big's waits can't end.
	last := len(big) - 1
	big[last].taken = 1
	h.reindex(big[last])
	h.keep(big[last-1], keptStart{})
	over, room := h.makeRoom(map[string]bool{"small": true}, 8)
	if over != "" || !room {
		t.Fatalf("makeRoom: over %q, room %v", over, room)
	}
	// big and mid tie at half each; by name, big goes first: its newest
	// endable wait is the one before the two that can't end.
	if !big[last-2].ended || big[last-2].bumpedFor != "big" {
		t.Fatalf("the newest endable wait of big didn't end: %+v", big[last-2])
	}
	for i, w := range big {
		if w.ended != (i == last-2) {
			t.Errorf("big wait %d ended = %v", i, w.ended)
		}
	}
	for i, w := range mid {
		if w.ended {
			t.Errorf("mid wait %d ended, though big was most over its share", i)
		}
	}
	for _, w := range append(append([]*waiter{}, big...), mid...) {
		h.remove(w)
	}
	if n := endableLen(&h); n != 0 || len(h.endable) != 0 {
		t.Fatalf("%d waits left in the index after every wait was removed", n)
	}
}

// The index follows a wait through its life: out when it takes an offer,
// back when the offer fails, out when it ends or keeps a start.
func TestHubEndableIndexFollowsTheWait(t *testing.T) {
	t.Parallel()

	var h workHub
	ws := fillCopy(&h, "acme", 8, true)
	h.mu.Lock()
	defer h.mu.Unlock()
	w := ws[0]
	if endableLen(&h) != 1 {
		t.Fatalf("index holds %d", endableLen(&h))
	}
	w.taken++
	h.reindex(w)
	if endableLen(&h) != 0 {
		t.Fatal("a wait that took an offer is still endable")
	}
	w.taken--
	h.reindex(w)
	if endableLen(&h) != 1 {
		t.Fatal("a wait whose offer failed isn't endable again")
	}
	w.ended = true
	h.reindex(w)
	if endableLen(&h) != 0 || w.endable != nil {
		t.Fatal("an ended wait is still endable")
	}
}

// With thousands of waits, makeRoom ends only waits of the organization
// most over its share: those of organizations within their share stay in
// the index untouched (it never reads them), and none ends.
func TestHubMakeRoomLeavesOrganizationsWithinShare(t *testing.T) {
	t.Parallel()

	var h workHub
	big := fillCopy(&h, "big", waitersMax-2000, true)
	var within [][]*waiter
	for i := range 10 {
		within = append(within, fillCopy(&h, fmt.Sprintf("org-%d", i), 200, true))
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	before := endableLen(&h)
	// 11 organizations plus the newcomer: share is waitersMax/12.
	over, room := h.makeRoom(map[string]bool{"new": true}, 8)
	if over != "" || !room {
		t.Fatalf("makeRoom: over %q, room %v", over, room)
	}
	if want := before - 1; endableLen(&h) != want {
		t.Fatalf("index holds %d, want %d: one wait of big ended", endableLen(&h), want)
	}
	ended := 0
	for _, w := range big {
		if w.ended {
			ended++
		}
	}
	if ended != 1 {
		t.Fatalf("%d of big's waits ended, want 1", ended)
	}
	for i, ws := range within {
		for _, w := range ws {
			if w.ended || w.endable == nil {
				t.Fatalf("org-%d's wait was touched", i)
			}
		}
	}
}

// perRepoSlots gives a repository's own cap from 1 to 10,000, and 100
// for anything else: no field, 0, negative, or over 10,000.
func TestHubPerRepoSlots(t *testing.T) {
	t.Parallel()

	var h workHub
	if got := h.perRepoSlots("acme/app"); got != 100 {
		t.Fatalf("no field: %d", got)
	}
	cap := map[string]int{"acme/app": 250, "acme/zero": 0, "acme/neg": -1, "acme/huge": 10001, "acme/max": 10000, "acme/one": 1}
	h.repoSlots = func(repo string) int { return cap[repo] }
	for repo, want := range map[string]int{"acme/app": 250, "acme/other": 100, "acme/zero": 100, "acme/neg": 100, "acme/huge": 100, "acme/max": 10000, "acme/one": 1} {
		if got := h.perRepoSlots(repo); got != want {
			t.Errorf("perRepoSlots(%q) = %d, want %d", repo, got, want)
		}
	}
	if got := h.tightestRepoSlots([]string{"acme/app", "acme/one", "acme/other"}); got != 1 {
		t.Errorf("tightestRepoSlots = %d, want 1", got)
	}
}

// A wait over its repository's own cap gets 429 with Retry-After 60 and
// that repository's number; another repository keeps 100.
func TestHubPerRepoCapAnswers429WithItsNumber(t *testing.T) {
	t.Parallel()

	app, srv, _ := workHubServer(t)
	app.hub.repoSlots = func(repo string) int {
		if repo == "acme/app" {
			return 3
		}
		return 0
	}
	h := &app.hub
	h.mu.Lock()
	h.init()
	for i := range 3 {
		h.add(&waiter{key: agenttoken.Claims{Nonce: fmt.Sprint("k", i)}, repos: map[string]bool{"acme/app": true, "acme/other": true}, got: make(chan *offer, 1)})
	}
	h.mu.Unlock()
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/work/wait", nil)
	req.Header.Set("Authorization", "Bearer "+orgWorker(t, app, "acme/app"))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	msg := fmt.Sprint(out["error"])
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") != "60" || !strings.HasPrefix(msg, "3 worker slots already wait for acme/app") {
		t.Fatalf("over the repository's cap: %d, Retry-After %q, %q", resp.StatusCode, resp.Header.Get("Retry-After"), msg)
	}
	// acme/other has 3 waits too, but its cap is the default 100.
	h.mu.Lock()
	n := h.slotsPerRepo["acme/other"]
	h.mu.Unlock()
	if n != 3 || h.perRepoSlots("acme/other") != 100 {
		t.Fatalf("acme/other: %d slots, cap %d", n, h.perRepoSlots("acme/other"))
	}
}
