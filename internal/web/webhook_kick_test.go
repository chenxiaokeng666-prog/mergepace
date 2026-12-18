package web

import (
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The dispatcher is kicked by the deliveries that change what it sees, once
// each, with the delivery's repository, and by no other. Deliveries use the
// filtered kick (KickIfLaunchers), never the "a launcher changed" one.
// Every signed delivery naming a repository, of any kind, is noted as
// arriving (Delivered), kick or not (#3501). Bursts are off here (see
// TestWebhookBurstKicksOnce).
func TestWebhookKicksTheDispatcher(t *testing.T) {
	t.Parallel()

	app, url, done := issuesApp(t)
	defer done()
	app.Router.Settle = -1
	var mu sync.Mutex
	var kicks, noted []string
	app.Launch.KickIfLaunchers = func(repo string) {
		mu.Lock()
		kicks = append(kicks, repo)
		mu.Unlock()
	}
	app.Launch.Delivered = func(repo string) {
		mu.Lock()
		noted = append(noted, repo)
		mu.Unlock()
	}
	tookNoted := func() []string {
		mu.Lock()
		defer mu.Unlock()
		out := noted
		noted = nil
		return out
	}
	var changed atomic.Int32
	app.Launch.Kick = func(string) { changed.Add(1) }
	defer func() {
		if n := changed.Load(); n != 0 {
			t.Errorf("deliveries called the launcher-changed kick %d times", n)
		}
	}()
	took := func() []string {
		mu.Lock()
		defer mu.Unlock()
		out := kicks
		kicks = nil
		return out
	}
	repo := `"repository":{"full_name":"acme/app","default_branch":"main"}`
	for _, c := range []struct {
		event, body string
		kick        bool
	}{
		{"pull_request", `{"action":"opened",` + repo + `}`, true},
		{"pull_request", `{"action":"synchronize",` + repo + `}`, true},
		{"pull_request", `{"action":"closed",` + repo + `,"pull_request":{"number":3,"merged":true,"closed_at":"` + stamp(time.Now()) + `"}}`, true},
		{"pull_request", `{"action":"closed",` + repo + `,"pull_request":{"number":3,"merged":false,"closed_at":"` + stamp(time.Now()) + `"}}`, true},
		{"pull_request_review", `{"action":"submitted",` + repo + `}`, true},
		{"pull_request", `{"action":"reopened",` + repo + `}`, true},
		{"pull_request", `{"action":"ready_for_review",` + repo + `}`, true},
		{"check_suite", `{"action":"completed",` + repo + `,"check_suite":{"head_sha":"abc"}}`, true},
		{"workflow_run", `{"action":"completed",` + repo + `,"workflow_run":{"head_sha":"abc","name":"ci"}}`, true},
		{"push", `{"ref":"refs/heads/main",` + repo + `}`, true},
		// Not relevant to the dispatcher.
		{"push", `{"ref":"refs/heads/claude/12-x",` + repo + `}`, false},
		{"push", `{"ref":"refs/tags/v1",` + repo + `}`, false},
		{"pull_request", `{"action":"labeled",` + repo + `}`, false},
		{"pull_request", `{"action":"edited",` + repo + `}`, false},
		{"pull_request_review", `{"action":"dismissed",` + repo + `}`, false},
		{"check_run", `{"action":"completed",` + repo + `,"check_run":{"head_sha":"abc","name":"test"}}`, false}, // once per job; the suite covers it
		{"check_run", `{"action":"created",` + repo + `,"check_run":{"head_sha":"abc","name":"test"}}`, false},
		{"workflow_run", `{"action":"requested",` + repo + `,"workflow_run":{"head_sha":"abc","name":"ci"}}`, false},
		{"issues", `{"action":"opened",` + repo + `,"issue":{"number":6}}`, false},
		{"ping", `{"zen":"hi",` + repo + `}`, false},
		{"push", `{"ref":"refs/heads/main"}`, false}, // no repository
	} {
		if code := deliver(t, url, c.event, c.body, sign("s3cret", c.body)); code != http.StatusNoContent && code != http.StatusOK {
			t.Fatalf("%s %s: got %d", c.event, c.body, code)
		}
		want := 0
		if c.kick {
			want = 1
		}
		if kicks := took(); len(kicks) != want || (want == 1 && kicks[0] != "acme/app") {
			t.Errorf("%s %s: kicks %v, want %d for acme/app", c.event, c.body, kicks, want)
		}
		wantNoted := 1
		if !strings.Contains(c.body, `"repository"`) {
			wantNoted = 0
		}
		if got := tookNoted(); len(got) != wantNoted || (wantNoted == 1 && got[0] != "acme/app") {
			t.Errorf("%s %s: noted %v as arriving, want %d for acme/app", c.event, c.body, got, wantNoted)
		}
	}
	// A delivery with a bad signature kicks nothing.
	body := `{"action":"opened",` + repo + `}`
	deliver(t, url, "pull_request", body, sign("wrong", body))
	if kicks := took(); len(kicks) != 0 {
		t.Errorf("an unsigned delivery kicked %v", kicks)
	}
	if got := tookNoted(); len(got) != 0 {
		t.Errorf("an unsigned delivery was noted as arriving: %v", got)
	}
}

// Without the dispatcher (no kicks set), deliveries work as before.
func TestWebhookWithoutDispatcher(t *testing.T) {
	t.Parallel()

	_, url, done := issuesApp(t)
	defer done()
	body := `{"action":"opened","repository":{"full_name":"acme/app","default_branch":"main"}}`
	if code := deliver(t, url, "pull_request", body, sign("s3cret", body)); code != http.StatusNoContent {
		t.Fatalf("got %d", code)
	}
}

// A burst of deliveries that change the router's view kicks the dispatcher
// once, when it settles, not once each (#3501).
func TestWebhookBurstKicksOnce(t *testing.T) {
	// Not parallel: it swaps afterFunc.
	app, url, done := issuesApp(t)
	defer done()
	var mu sync.Mutex
	var kicks int
	var waits []time.Duration
	var follow []func()
	app.Launch.KickIfLaunchers = func(string) { mu.Lock(); kicks++; mu.Unlock() }
	old := afterFunc
	afterFunc = func(d time.Duration, f func()) {
		mu.Lock()
		waits = append(waits, d)
		follow = append(follow, f)
		mu.Unlock()
	}
	t.Cleanup(func() { afterFunc = old })
	repo := `"repository":{"full_name":"acme/app","default_branch":"main"}`
	for range 5 {
		body := `{"action":"completed",` + repo + `,"workflow_run":{"head_sha":"abc","name":"ci","head_branch":"main"}}`
		if code := deliver(t, url, "workflow_run", body, sign("s3cret", body)); code != http.StatusNoContent && code != http.StatusOK {
			t.Fatalf("got %d", code)
		}
	}
	mu.Lock()
	n, w, f := kicks, slices.Clone(waits), slices.Clone(follow)
	mu.Unlock()
	if n != 0 || len(w) != 1 || w[0] <= 0 {
		t.Fatalf("during the burst: %d kicks, follow-ups after %v; want none, and one follow-up later", n, w)
	}
	f[0]()
	mu.Lock()
	defer mu.Unlock()
	if kicks != 1 {
		t.Fatalf("once settled: %d kicks, want 1", kicks)
	}
}
