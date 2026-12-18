package web

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// #1450: a key held for the code host's limits is told when it gets work
// again with the day when that isn't today, and with a Retry-After until
// then, so the worker waits once rather than ask again and again.
func TestHostHeldAnswerSaysDayAndRetryAfter(t *testing.T) {
	t.Parallel()

	app, srv, _ := workHubServer(t)
	c := newClock(time.Date(2026, 11, 12, 23, 0, 0, 0, time.UTC)).set(app)
	tok, w := worker(t, app, "builder")
	app.hub.mu.Lock()
	app.hub.init()
	app.hub.ackedBy.Put(ackKey("acme/app", "s-1"), ackedKey{repo: "acme/app", nonce: w.Nonce})
	app.hub.mu.Unlock()
	until := c.now().Add(90 * time.Minute) // 00:30 tomorrow
	app.hub.hostLimited("acme/app", "s-1", until, c.now())

	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/work/wait?tiers=standard", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]string
	json.NewDecoder(resp.Body).Decode(&out)
	want := "Your agent hit or came close to GitHub's limit; it gets work again at 13 Nov 00:30 UTC. Nothing to do: this computer's key waits until then."
	if resp.StatusCode != http.StatusOK || out["problem"] != want {
		t.Fatalf("held key's wait: %d %q, want %q", resp.StatusCode, out["problem"], want)
	}
	if got := resp.Header.Get("Retry-After"); got != strconv.Itoa(90*60) {
		t.Errorf("Retry-After = %q, want %d", got, 90*60)
	}
	// Today's reset says the time alone; a part second counts as a whole.
	now := time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)
	if p := hostProblem(now.Add(time.Hour), now); !strings.Contains(p, "again at 10:00 UTC.") {
		t.Errorf("today's reset: %q", p)
	}
	if got := hostRetryAfter(now.Add(1500*time.Millisecond), now); got != "2" {
		t.Errorf("Retry-After for 1.5 s = %q, want 2", got)
	}
	if got := hostRetryAfter(now.Add(-time.Second), now); got != "1" {
		t.Errorf("Retry-After for a past end = %q, want 1", got)
	}
}

// #1450: when every waiting worker of a role is held for the code host's
// limits, the worker kind says until when (HeldUntil), so the dispatcher's
// hold names the limit and its reset instead of saying no worker waits;
// a key held for silent starts, another tier or role, or a hold that
// ended, doesn't count.
func TestWorkerKindHeldUntil(t *testing.T) {
	t.Parallel()

	app, srv, _ := workHubServer(t)
	c := newClock(time.Now()).set(app)
	kind := workerKind{app}
	tok, w := worker(t, app, "builder")
	tok2, w2 := worker(t, app, "builder")
	app.hub.mu.Lock()
	app.hub.init()
	app.hub.ackedBy.Put(ackKey("acme/app", "s-1"), ackedKey{repo: "acme/app", nonce: w.Nonce})
	app.hub.mu.Unlock()
	if _, held := kind.HeldUntil("acme/app", "builder", "standard"); held {
		t.Fatal("held with no worker known")
	}
	until := c.now().Add(40 * time.Minute)
	app.hub.hostLimited("acme/app", "s-1", until, c.now())
	if _, out := getJSON(t, srv.URL+"/api/v1/work/wait?tiers=standard", tok); out["problem"] == nil {
		t.Fatalf("held key's wait: %v", out)
	}
	if kind.Available("acme/app", "builder", "standard") {
		t.Fatal("available with only a held key")
	}
	if got, held := kind.HeldUntil("Acme/App", "builder", "standard"); !held || !got.Equal(until) {
		t.Fatalf("HeldUntil = %v, %v, want %v", got, held, until)
	}
	if _, held := kind.HeldUntil("acme/app", "reviewer", "standard"); held {
		t.Error("held for a role the key doesn't serve")
	}
	if _, held := kind.HeldUntil("acme/app", "builder", "strong"); held {
		t.Error("held for a tier the key doesn't serve")
	}
	if _, held := kind.HeldUntil("other/app", "builder", "standard"); held {
		t.Error("held for a repository the key doesn't serve")
	}

	// A second key held for its account, ending sooner: the first reset
	// counts.
	sooner := c.now().Add(10 * time.Minute)
	app.hub.mu.Lock()
	app.hub.acctHeld = map[string]time.Time{w2.Nonce: sooner}
	app.hub.mu.Unlock()
	getJSON(t, srv.URL+"/api/v1/work/wait?tiers=standard", tok2)
	if got, held := kind.HeldUntil("acme/app", "builder", "standard"); !held || !got.Equal(sooner) {
		t.Fatalf("HeldUntil with two keys = %v, %v, want %v", got, held, sooner)
	}

	// Held for silent starts too: that hold isn't the code host's.
	app.hub.mu.Lock()
	app.hub.held[w2.Nonce] = true
	app.hub.mu.Unlock()
	if got, held := kind.HeldUntil("acme/app", "builder", "standard"); !held || !got.Equal(until) {
		t.Fatalf("HeldUntil with one key held for silent starts = %v, %v, want %v", got, held, until)
	}

	// Once the holds end, nothing is held.
	c.add(time.Hour)
	if _, held := kind.HeldUntil("acme/app", "builder", "standard"); held {
		t.Fatal("held after the reset")
	}
	// The refused waits are dropped once their holds ended.
	app.hub.mu.Lock()
	app.hub.noteHostRefused(&waiter{key: w}, c.now())
	n := len(app.hub.hostRefused)
	app.hub.mu.Unlock()
	if n != 1 {
		t.Errorf("%d refused waits kept, want only the one just noted", n)
	}
}

// #1450: hostLimited drops past holds by the server's clock, not the real
// one.
func TestHostLimitedFollowsServerClock(t *testing.T) {
	t.Parallel()

	app, _, _ := workHubServer(t)
	c := newClock(time.Now().Add(48 * time.Hour)).set(app)
	_, w := worker(t, app, "builder")
	h := &app.hub
	h.mu.Lock()
	h.init()
	h.hostHeld = map[string]time.Time{"past": c.now().Add(-time.Minute)} // still ahead of the real clock
	h.ackedBy.Put(ackKey("acme/app", "s-1"), ackedKey{repo: "acme/app", nonce: w.Nonce})
	h.mu.Unlock()
	h.hostLimited("acme/app", "s-1", c.now().Add(time.Hour), c.now())
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.hostHeld["past"]; ok || len(h.hostHeld) != 1 {
		t.Errorf("holds = %v, want only the new one", h.hostHeld)
	}
}
