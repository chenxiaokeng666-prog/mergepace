package web

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/lease"
	"github.com/mergepace/mergepace/internal/route"
)

// fastKeys is the launcher store with FastEndedWorkerKeys answering keys
// (or err).
type fastKeys struct {
	*stateLaunchers
	keys map[string]time.Time
	err  error
}

func (f *fastKeys) FastEndedWorkerKeys(context.Context, time.Time) (map[string]time.Time, error) {
	return f.keys, f.err
}

// A worker key whose last two runs ended at once gets no work for an hour
// and is told what to check, not the silent-start text; then it gets one
// more try (#6509).
func TestWorkerKeyWhoseAgentEndsAtOnceIsHeldForAnHour(t *testing.T) {
	t.Parallel()

	app, srv, db := workHubServer(t)
	c := newClock(time.Now()).set(app)
	ctx := context.Background()
	tok, w := worker(t, app, "builder")
	fk := &fastKeys{stateLaunchers: db, keys: map[string]time.Time{w.Nonce: c.now().Add(-10 * time.Minute)}}
	app.Launch.Store = fk
	app.hub.mu.Lock()
	app.hub.init() // as a sweep after the first wait
	app.hub.mu.Unlock()

	app.readHeld(ctx, fk, c.now())
	code, out := getJSON(t, srv.URL+"/api/v1/work/wait?tiers=standard", tok)
	if code != 200 || out["problem"] != fastHeldProblem {
		t.Fatalf("held key's wait: %d %v, want %q", code, out, fastHeldProblem)
	}
	if kind := (workerKind{app}); kind.Available("acme/app", "builder", "standard") {
		t.Fatal("a held key's worker is available")
	}

	// A read that fails keeps the hold.
	fk.keys, fk.err = nil, errors.New("down")
	app.readHeld(ctx, fk, c.now())
	if _, out := getJSON(t, srv.URL+"/api/v1/work/wait?tiers=standard", tok); out["problem"] != fastHeldProblem {
		t.Fatalf("after a failed read: %v", out)
	}

	// The hold ends an hour after the newer report.
	fk.keys, fk.err = map[string]time.Time{w.Nonce: c.now().Add(-10 * time.Minute)}, nil
	c.add(fastEndHold)
	app.readHeld(ctx, fk, c.now())
	app.hub.mu.Lock()
	held := app.hub.held[w.Nonce] || app.hub.fastHeld[w.Nonce]
	app.hub.mu.Unlock()
	if held {
		t.Fatal("still held an hour after the last fast end")
	}

	// No fast ends: not held.
	fk.keys = nil
	app.readHeld(ctx, fk, c.now())
	if _, out := getJSON(t, srv.URL+"/api/v1/work/wait?tiers=standard", tok); out["problem"] != nil {
		t.Fatalf("a key with no fast ends was told %v", out)
	}
}

// A give-back that says its agent ended at once is believed only for a
// young claim: an agent that held a task for long can't use it to keep the
// task from being set aside.
func TestEndedFastIsBelievedOnlyForAYoungClaim(t *testing.T) {
	t.Parallel()

	app, _, _ := workHubServer(t)
	c := newClock(time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)).set(app)
	now := c.now()
	saved := map[string]int{}
	app.Router.GiveBacks = countingGiveBacks(saved)
	for name, tc := range map[string]struct {
		granted time.Time
		flag    bool
		want    bool
	}{
		"young":     {now.Add(-time.Minute), true, true},
		"no flag":   {now.Add(-time.Minute), false, false},
		"too old":   {now.Add(-agentFailFast - fastEndGrace - time.Second), true, false},
		"at limit":  {now.Add(-agentFailFast - fastEndGrace), true, true},
		"just made": {now, true, true},
	} {
		task := "#" + name
		app.noteEndedFast(lease.Lease{Repo: "acme/app", Task: task, Granted: tc.granted}, tc.flag)
		app.Router.NoteGiveBack("acme/app", task, now)
		if got := saved[task] == 0; got != tc.want {
			t.Errorf("%s: left out of the count %v, want %v", name, got, tc.want)
		}
	}
}

// countingGiveBacks counts the give-backs saved, by task.
type countingGiveBacks map[string]int

func (c countingGiveBacks) SaveGiveBack(_ context.Context, _, task string, _ route.GiveBack) error {
	c[task]++
	return nil
}

func (c countingGiveBacks) GiveBacks(context.Context, string, []string) (map[string][]route.GiveBack, error) {
	return nil, nil
}

func (c countingGiveBacks) EndGiveBacks(context.Context, string, string, time.Time) error { return nil }
