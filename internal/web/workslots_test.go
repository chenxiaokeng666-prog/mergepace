package web

// Slots on the server (#653): a wait carries its worker's free slots, may
// get that many offers, keeps them counted between two waits, and the
// limits count slots.

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/launcher"
)

// offerIDs is the start IDs a wait's answer carries in "starts", checking
// that "start" is the first of them.
func offerIDs(t *testing.T, out map[string]any) []string {
	t.Helper()
	list, _ := out["starts"].([]any)
	var ids []string
	for _, o := range list {
		ids = append(ids, o.(map[string]any)["start_id"].(string))
	}
	if len(ids) > 0 {
		first, _ := out["start"].(map[string]any)
		if first == nil || first["start_id"] != ids[0] {
			t.Fatalf("start %v isn't the first of starts %v", out["start"], ids)
		}
	}
	return ids
}

// offered records id as the dispatcher does and marks it offered.
func offered(t *testing.T, db *stateLaunchers, id string, now time.Time) launcher.Start {
	t.Helper()
	record(t, db, id, "builder", now)
	if ok, _ := db.OfferStart(context.Background(), "acme/app", id, "standard", now); !ok {
		t.Fatalf("%s not offered", id)
	}
	return db.start(id)
}

// One wait gets as many offers as it has free slots, and no more.
func TestOneWaitGetsOneOfferPerFreeSlot(t *testing.T) {
	t.Parallel()

	app, _, db := workHubServer(t)
	now := app.Now()
	w := &waiter{key: agenttoken.Claims{Nonce: "k3", Role: "builder"}, tiers: map[string]bool{"standard": true},
		repos: map[string]bool{"acme/app": true}, slots: 3, got: make(chan *offer, 3)}
	h := &app.hub
	h.mu.Lock()
	h.init()
	h.add(w)
	h.mu.Unlock()
	for i := range 3 {
		if !app.offerStart(context.Background(), db, offered(t, db, fmt.Sprintf("s-0000aa0%d", i), now)) {
			t.Fatalf("offer %d not given", i)
		}
	}
	if app.offerStart(context.Background(), db, offered(t, db, "s-0000aa09", now)) {
		t.Fatal("a fourth offer given to a wait with 3 slots")
	}
	if (workerKind{app}).Available("acme/app", "builder", "standard") {
		t.Fatal("available with every slot offered")
	}
	if len(w.got) != 3 {
		t.Fatalf("%d offers on the wait, want 3", len(w.got))
	}
	for i := range 3 {
		if st := db.start(fmt.Sprintf("s-0000aa0%d", i)); st.Offer != launcher.OfferAnswered || st.Holder != "k3" {
			t.Fatalf("start %d: %+v", i, st)
		}
	}
	if st := db.start("s-0000aa09"); st.Offer != launcher.OfferOffered {
		t.Fatalf("the fourth start: %+v", st)
	}
}

// A wait that answers with offers keeps its other free slots counted as
// waiting until the worker waits again (no gap): starts given meanwhile
// come all at once on the next wait, each with its own start ID and start
// key. A wait whose slots are all offered doesn't linger.
func TestSlotsCountedAcrossWaits(t *testing.T) {
	t.Parallel()

	app, srv, db := workHubServer(t)
	app.WaitLength = 5 * time.Second
	c := newClock(time.Now()).set(app)
	tok, k := worker(t, app, "builder")
	kind := workerKind{app}
	first := waitFor(srv.URL+"/api/v1/work/wait?slots=3", tok)
	waitUntil(t, "a worker to be waiting", func() bool { return kind.Available("acme/app", "builder", "standard") })
	app.offerStart(context.Background(), db, offered(t, db, "s-0000bb01", c.now()))
	if ids := offerIDs(t, <-first); len(ids) != 1 || ids[0] != "s-0000bb01" {
		t.Fatalf("first wait: %v", ids)
	}
	// Between two waits: 2 slots still count as waiting, for the dispatcher
	// and for the limits.
	app.hub.mu.Lock()
	slots, all := app.hub.slotsPerRepo["acme/app"], app.hub.slotsAll
	app.hub.mu.Unlock()
	if slots != 3 || all != 3 {
		t.Fatalf("slots counted between waits: repo %d, all %d; want 3", slots, all)
	}
	if !kind.Available("acme/app", "builder", "standard") {
		t.Fatal("a worker with free slots looks empty between two waits")
	}
	// The dispatcher starts two more meanwhile: kept for the next wait.
	for _, id := range []string{"s-0000bb02", "s-0000bb03"} {
		req := record(t, db, id, "builder", c.now())
		kept := func() {
			waitUntil(t, "the start to be kept for the next wait", func() bool {
				app.hub.mu.Lock()
				defer app.hub.mu.Unlock()
				return app.hub.keptFor[id] != nil
			})
		}
		if out := startLeftPending(kind, launcher.Launcher{Tier: "standard"}, req, kept); out.Result != launcher.ResultPending {
			t.Fatalf("start %s through a lingering wait: %+v", id, out)
		}
	}
	if kind.Available("acme/app", "builder", "standard") {
		t.Fatal("available with all 3 slots given")
	}
	// The next wait gets both at once.
	code, out := getJSON(t, srv.URL+"/api/v1/work/wait?slots=2", tok)
	ids := offerIDs(t, out)
	if code != http.StatusOK || strings.Join(ids, ",") != "s-0000bb02,s-0000bb03" {
		t.Fatalf("second wait: %d %v", code, out)
	}
	// Every slot of that wait was offered: it doesn't linger.
	app.hub.mu.Lock()
	_, still := app.hub.waiting[k.Nonce]
	app.hub.mu.Unlock()
	if still {
		t.Fatal("a wait with every slot offered still counts as waiting")
	}
	// Each is confirmed on its own, with its own start key.
	keys := map[string]bool{}
	for _, id := range []string{"s-0000bb01", "s-0000bb02", "s-0000bb03"} {
		st, ack := post(t, srv.URL+"/api/v1/work/ack", tok, `{"start_id":"`+id+`"}`)
		if st != http.StatusOK || ack["start_id"] != id {
			t.Fatalf("ack %s: %d %v", id, st, ack)
		}
		keys[ack["token"].(string)] = true
	}
	if len(keys) != 3 {
		t.Fatalf("%d start keys for 3 starts", len(keys))
	}
}

// A lingering wait whose worker doesn't come back within lingerFor stops
// counting; the start kept for it stays offered and goes to the next
// worker that waits.
func TestLingeringWaitEnds(t *testing.T) {
	t.Parallel()

	app, srv, db := workHubServer(t)
	app.WaitLength = 5 * time.Second
	c := newClock(time.Now()).set(app)
	tok, _ := worker(t, app, "builder")
	other, _ := worker(t, app, "builder")
	kind := workerKind{app}
	first := waitFor(srv.URL+"/api/v1/work/wait?slots=2", tok)
	waitUntil(t, "a worker to be waiting", func() bool { return kind.Available("acme/app", "builder", "standard") })
	app.offerStart(context.Background(), db, offered(t, db, "s-0000cc01", c.now()))
	<-first
	if st, _ := post(t, srv.URL+"/api/v1/work/ack", tok, `{"start_id":"s-0000cc01"}`); st != http.StatusOK {
		t.Fatalf("ack: %d", st)
	}
	if !app.offerStart(context.Background(), db, offered(t, db, "s-0000cc02", c.now())) {
		t.Fatal("not kept for the lingering wait")
	}
	if st := db.start("s-0000cc02"); st.Offer != launcher.OfferOffered {
		t.Fatalf("a kept start isn't offered any more: %+v", st)
	}
	c.add(lingerFor + time.Second)
	app.sweepWorkerStarts(context.Background()) // drops it; nobody else waits yet
	app.hub.mu.Lock()
	all := app.hub.slotsAll
	app.hub.mu.Unlock()
	if all != 0 {
		t.Fatalf("%d slots still counted after the wait stopped lingering", all)
	}
	got := waitFor(srv.URL+"/api/v1/work/wait", other)
	waiting(app, 1)
	app.sweepWorkerStarts(context.Background())
	if ids := offerIDs(t, <-got); len(ids) != 1 || ids[0] != "s-0000cc02" {
		t.Fatalf("the kept start didn't go to the next worker: %v", ids)
	}
}

// The limits count slots: a wait's slots count against each repository of
// its key and once against the copy's limit.
func TestWaitLimitsCountSlots(t *testing.T) {
	t.Parallel()

	app, srv, _ := workHubServer(t)
	now := app.Now()
	tok, k, _ := app.Tokens.MakeWorker([]string{"acme/app", "acme/web"}, "builder", "", 0, now)
	app.Issued.Add(k, now)
	h := &app.hub
	h.mu.Lock()
	h.init()
	// 12 workers with 8 slots each wait for acme/web: 96 of 100.
	for i := range 12 {
		h.add(&waiter{key: agenttoken.Claims{Nonce: fmt.Sprint("w", i)}, repos: map[string]bool{"acme/web": true}, slots: 8, got: make(chan *offer, 8)})
	}
	h.mu.Unlock()
	if st, out := getJSON(t, srv.URL+"/api/v1/work/wait?slots=5", tok); st != http.StatusTooManyRequests || !strings.Contains(fmt.Sprint(out["error"]), "acme/web") {
		t.Fatalf("5 more slots on a repository with 96: %d %v", st, out)
	}
	if st, _ := getJSON(t, srv.URL+"/api/v1/work/wait?slots=4", tok); st != http.StatusOK {
		t.Fatalf("4 more slots on a repository with 96: %d", st)
	}
	h.mu.Lock()
	all, web, appSlots := h.slotsAll, h.slotsPerRepo["acme/web"], h.slotsPerRepo["acme/app"]
	h.mu.Unlock()
	if all != 96 || web != 96 || appSlots != 0 {
		t.Fatalf("after the wait ended: all %d, acme/web %d, acme/app %d", all, web, appSlots)
	}
	// The copy's limit: slots, not connections.
	h.mu.Lock()
	h.slotsAll = waitersMax - 2
	h.mu.Unlock()
	if st, _ := getJSON(t, srv.URL+"/api/v1/work/wait?slots=3&repo=acme/app", tok); st != http.StatusTooManyRequests {
		t.Fatalf("3 slots with 2 left on the copy: %d", st)
	}
	if st, _ := getJSON(t, srv.URL+"/api/v1/work/wait?slots=2&repo=acme/app", tok); st != http.StatusOK {
		t.Fatalf("2 slots with 2 left on the copy: %d", st)
	}
	for _, bad := range []string{"0", "9", "x", "-1"} {
		if st, _ := getJSON(t, srv.URL+"/api/v1/work/wait?slots="+bad, tok); st != http.StatusUnprocessableEntity {
			t.Fatalf("slots=%s: %d", bad, st)
		}
	}
}

// An answer still being recorded when the wait ends on another offer is
// passed on to the key's next wait: the wait lingers for it, the next wait
// gets it without asking the database again, and its ack works.
func TestAnswerRecordedAsWaitEndsGoesToNextWait(t *testing.T) {
	t.Parallel()

	app, srv, db := workHubServer(t)
	app.WaitLength = 5 * time.Second
	c := newClock(time.Now()).set(app)
	tok, k := worker(t, app, "builder")
	kind := workerKind{app}
	var answers atomic.Int32
	in, release := make(chan struct{}), make(chan struct{})
	db.onAnswer = func() {
		if answers.Add(1) == 1 {
			close(in)
			<-release // B stays inside AnswerStart until A has ended the wait
		}
	}
	first := waitFor(srv.URL+"/api/v1/work/wait?slots=2", tok)
	waitUntil(t, "a worker to be waiting", func() bool { return kind.Available("acme/app", "builder", "standard") })
	b, a := offered(t, db, "s-0000dd0b", c.now()), offered(t, db, "s-0000dd0a", c.now())
	gaveB := make(chan bool, 1)
	go func() { gaveB <- app.offerStart(context.Background(), db, b) }()
	<-in
	if !app.offerStart(context.Background(), db, a) {
		t.Fatal("A not given")
	}
	if ids := offerIDs(t, <-first); len(ids) != 1 || ids[0] != "s-0000dd0a" {
		t.Fatalf("first wait: %v", ids)
	}
	close(release)
	if !<-gaveB {
		t.Fatal("B not given")
	}
	app.hub.mu.Lock()
	w := app.hub.waiting[k.Nonce]
	var kept []keptStart
	if w != nil {
		kept = w.kept
	}
	_, ended := app.hub.endedAnswerLRU().Get("s-0000dd0b")
	app.hub.mu.Unlock()
	if len(kept) != 1 || kept[0].st.ID != "s-0000dd0b" || !kept[0].answered {
		t.Fatalf("B isn't kept for the next wait: wait %v, kept %+v", w != nil, kept)
	}
	if !ended {
		t.Fatal("B isn't noted as answered to an ended wait")
	}
	code, out := getJSON(t, srv.URL+"/api/v1/work/wait?slots=1", tok)
	if ids := offerIDs(t, out); code != http.StatusOK || len(ids) != 1 || ids[0] != "s-0000dd0b" {
		t.Fatalf("next wait: %d %v", code, out)
	}
	if n := answers.Load(); n != 2 {
		t.Fatalf("AnswerStart called %d times, want 2 (B isn't answered again)", n)
	}
	app.hub.mu.Lock()
	_, ended = app.hub.endedAnswerLRU().Get("s-0000dd0b")
	app.hub.mu.Unlock()
	if ended {
		t.Fatal("B still noted as answered to an ended wait after it reached the worker")
	}
	for _, id := range []string{"s-0000dd0a", "s-0000dd0b"} {
		if st, ack := post(t, srv.URL+"/api/v1/work/ack", tok, `{"start_id":"`+id+`"}`); st != http.StatusOK || ack["start_id"] != id {
			t.Fatalf("ack %s: %d %v", id, st, ack)
		}
	}
}

// A start kept for a lingering wait stays offered, so the sweep sees it
// again: it isn't kept twice, the wait's other free slot still shows, and
// the next wait gets each kept start once.
func TestKeptStartNotKeptTwice(t *testing.T) {
	t.Parallel()

	app, srv, db := workHubServer(t)
	app.WaitLength = 5 * time.Second
	c := newClock(time.Now()).set(app)
	tok, k := worker(t, app, "builder")
	kind := workerKind{app}
	first := waitFor(srv.URL+"/api/v1/work/wait?slots=3", tok)
	waitUntil(t, "a worker to be waiting", func() bool { return kind.Available("acme/app", "builder", "standard") })
	app.offerStart(context.Background(), db, offered(t, db, "s-0000ee01", c.now()))
	<-first
	if !app.offerStart(context.Background(), db, offered(t, db, "s-0000ee02", c.now())) {
		t.Fatal("not kept for the lingering wait")
	}
	app.sweepWorkerStarts(context.Background()) // sees s-0000ee02 offered again
	app.sweepWorkerStarts(context.Background())
	app.hub.mu.Lock()
	n := len(app.hub.waiting[k.Nonce].kept)
	app.hub.mu.Unlock()
	if n != 1 {
		t.Fatalf("%d kept starts, want 1", n)
	}
	if !kind.Available("acme/app", "builder", "standard") {
		t.Fatal("a lingering wait with a free slot looks full")
	}
	app.offerStart(context.Background(), db, offered(t, db, "s-0000ee03", c.now()))
	code, out := getJSON(t, srv.URL+"/api/v1/work/wait?slots=2", tok)
	if ids := offerIDs(t, out); code != http.StatusOK || strings.Join(ids, ",") != "s-0000ee02,s-0000ee03" {
		t.Fatalf("next wait: %d %v", code, out)
	}
	app.hub.mu.Lock()
	left := len(app.hub.keptFor)
	app.hub.mu.Unlock()
	if left != 0 {
		t.Fatalf("%d starts still noted as kept", left)
	}
}
