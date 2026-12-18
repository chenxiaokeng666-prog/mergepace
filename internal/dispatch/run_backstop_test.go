package dispatch

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mergepace/mergepace/internal/launcher"
)

func TestBackstopRunsEveryRepositoryAtMostFourAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		var repos []string
		for i := 0; i < 12; i++ {
			repo := fmt.Sprintf("acme/repo-%d", i)
			repos = append(repos, repo)
			h.addLauncher(fmt.Sprintf("l-builder%05d", i), repo, launcher.RoleBuilder)
		}
		var mu sync.Mutex
		ran := map[string]int{}
		var now, most int
		h.runner.RepoFacts = func(_ context.Context, repo string) (RepoFacts, error) {
			mu.Lock()
			ran[repo]++
			now++
			if now > most {
				most = now
			}
			mu.Unlock()
			time.Sleep(20 * time.Millisecond)
			mu.Lock()
			now--
			mu.Unlock()
			h.clock.Add(time.Minute)                         // each repository is due again a minute on
			return RepoFacts{Repo: repo, AgentPulls: 1}, nil // busy, no deliveries: every minute
		}
		h.runner.second = time.Millisecond // a 60 ms minute
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			h.runner.Loop(ctx, func(context.Context) []string { return repos })
			close(done)
		}()
		waitFor(t, func() bool {
			mu.Lock()
			defer mu.Unlock()
			for _, r := range repos {
				if ran[r] < 2 {
					return false
				}
			}
			return true
		})
		cancel()
		<-done
		mu.Lock()
		defer mu.Unlock()
		if most > MaxRuns {
			t.Fatalf("%d runs at once, want at most %d", most, MaxRuns)
		}
	})
}

func TestOffsetSpreadsRepositories(t *testing.T) {
	if Offset("Acme/App") != Offset("acme/app") {
		t.Fatal("the offset depends on the name's case")
	}
	seconds := map[time.Duration]bool{}
	for i := 0; i < 200; i++ {
		o := Offset(fmt.Sprintf("acme/repo-%d", i))
		if o < 0 || o >= time.Minute || o%time.Second != 0 {
			t.Fatalf("offset %v isn't a whole second in the minute", o)
		}
		seconds[o] = true
	}
	if len(seconds) < 40 {
		t.Fatalf("200 repositories share only %d seconds", len(seconds))
	}
	b := spread([]string{"acme/app", "ACME/APP", "acme/other"}, time.Second)
	n := 0
	for _, bucket := range b {
		n += len(bucket)
	}
	if n != 2 {
		t.Fatalf("a repository listed twice runs twice: %v", b)
	}
}

// #373: Loop passes its context to repos and reads it in the background,
// so a slow repos delays neither kicks nor the shutdown.
func TestLoopSlowReposDelaysNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.addLauncher("l-builder00001", "acme/app", launcher.RoleBuilder)
		h.runner.KickDelay = 10 * time.Millisecond
		h.runner.second = time.Millisecond
		gotCtx := make(chan context.Context, 1)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			h.runner.Loop(ctx, func(c context.Context) []string {
				select {
				case gotCtx <- c:
				default:
				}
				<-c.Done() // slow: answers only when the loop ends
				return nil
			})
			close(done)
		}()
		waitFor(t, func() bool {
			h.runner.mu.Lock()
			defer h.runner.mu.Unlock()
			return h.runner.loopCtx != nil
		})
		at := time.Now()
		h.runner.Kick("acme/app")
		waitFor(t, func() bool { return h.calls.Load() == 1 })
		if took := time.Since(at); took > 2*time.Second {
			t.Fatalf("a kick took %v while repos was slow", took)
		}
		if c := <-gotCtx; c.Err() != nil {
			t.Fatal("repos got an ended context")
		}
		at = time.Now()
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("Loop didn't end while repos was slow")
		}
		if took := time.Since(at); took > time.Second {
			t.Fatalf("shutdown took %v", took)
		}
	})
}

// loopHarness starts Loop with no ticks (second is an hour), so a test calls
// backstop itself and moves the fake clock.
func (h *harness) loopOnly(t *testing.T) {
	t.Helper()
	h.runner.second = time.Hour
	h.runner.KickDelay = time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		h.runner.Loop(ctx, func(context.Context) []string { return nil })
		close(done)
	}()
	t.Cleanup(func() { cancel(); <-done })
	waitFor(t, func() bool {
		h.runner.mu.Lock()
		defer h.runner.mu.Unlock()
		return h.runner.loopCtx != nil
	})
}

// idle waits until no run of acme/app is waiting or running.
func (h *harness) idle(t *testing.T) {
	t.Helper()
	waitFor(t, func() bool {
		h.runner.mu.Lock()
		defer h.runner.mu.Unlock()
		return !h.runner.waiting["acme/app"] && !h.runner.running["acme/app"]
	})
}

func TestBackstopEvery(t *testing.T) {
	t.Parallel()
	now := start0
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	cases := []struct {
		name    string
		p       repoPace
		every   time.Duration
		stopped bool
	}{
		{"busy, deliveries arrive", repoPace{active: ago(time.Hour), delivery: ago(14 * time.Minute), busy: true}, BackstopLive, false},
		{"busy, deliveries stopped", repoPace{active: ago(time.Hour), delivery: ago(16 * time.Minute), busy: true}, BackstopFallback, false},
		{"busy, no delivery ever seen", repoPace{active: ago(time.Hour), busy: true}, BackstopFallback, false},
		{"an event just now counts as busy", repoPace{active: ago(time.Minute), delivery: ago(time.Minute)}, BackstopLive, false},
		{"quiet for 20 minutes", repoPace{active: ago(20 * time.Minute), delivery: ago(20 * time.Minute)}, 30 * time.Minute, false},
		{"quiet for 3 hours", repoPace{active: ago(3 * time.Hour)}, time.Hour, false},
		{"quiet for a day", repoPace{active: ago(24 * time.Hour)}, 3 * time.Hour, false},
		{"quiet for 7 days", repoPace{active: ago(StopAfter)}, 0, true},
	}
	for _, c := range cases {
		every, stopped := backstopEvery(c.p, now)
		if every != c.every || stopped != c.stopped {
			t.Errorf("%s: every %v stopped %v, want %v %v", c.name, every, stopped, c.every, c.stopped)
		}
	}
}

func TestBackstopSlowsWhileDeliveriesArriveAndFallsBackWhenTheyStop(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.addLauncher("l-builder00001", "acme/app", launcher.RoleBuilder)
	h.facts.AgentPulls = 1 // work going on: busy
	h.loopOnly(t)

	h.runner.Delivered("acme/app")
	if !h.runner.backstop("acme/app") { // the first run after start is due
		t.Fatal("the first backstop didn't run")
	}
	h.idle(t)
	for i := 1; i <= 9; i++ { // 9 minutes, deliveries arriving
		h.clock.Add(time.Minute)
		h.runner.Delivered("acme/app")
		if h.runner.backstop("acme/app") {
			t.Fatalf("minute %d: the backstop ran while deliveries arrive", i)
		}
	}
	h.clock.Add(time.Minute)
	h.runner.Delivered("acme/app")
	if !h.runner.backstop("acme/app") {
		t.Fatal("after 10 minutes the backstop didn't run")
	}
	h.idle(t)

	// Deliveries stop: after 15 minutes of silence it runs every minute.
	h.clock.Add(WebhookSilence)
	if !h.runner.backstop("acme/app") {
		t.Fatal("deliveries stopped, but the backstop didn't run")
	}
	h.idle(t)
	h.clock.Add(time.Minute)
	if !h.runner.backstop("acme/app") {
		t.Fatal("with no deliveries the backstop didn't run again a minute later")
	}
	h.idle(t)

	// The next delivery brings the 10 minutes back.
	h.runner.Delivered("acme/app")
	h.clock.Add(time.Minute)
	if h.runner.backstop("acme/app") {
		t.Fatal("after a delivery the backstop still ran every minute")
	}
}

func TestBackstopBacksOffAsARepositoryGoesQuietAndStops(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.addLauncher("l-builder00001", "acme/app", launcher.RoleBuilder)
	h.loopOnly(t) // no facts: nothing going on, so quiet
	h.runner.Delivered("acme/app")
	h.clock.Add(BusyFor)
	step := func(after, want time.Duration) {
		t.Helper()
		h.clock.Add(after)
		if !h.runner.backstop("acme/app") {
			t.Fatalf("at %v the backstop didn't run", h.clock.Now().Sub(start0))
		}
		h.idle(t)
		h.clock.Add(want - want/10)
		if h.runner.backstop("acme/app") {
			t.Fatalf("it ran sooner than %v", want)
		}
	}
	step(0, 30*time.Minute)
	h.clock.Add(time.Hour)
	step(0, time.Hour)
	h.clock.Add(7 * time.Hour)
	step(0, 3*time.Hour)

	// After 7 quiet days it stops, and a kick starts it again.
	h.clock.Add(StopAfter)
	if h.runner.backstop("acme/app") {
		t.Fatal("the backstop ran after 7 quiet days")
	}
	before := h.calls.Load()
	h.runner.Kick("acme/app")
	waitFor(t, func() bool { return h.calls.Load() > before })
	h.idle(t)
	h.clock.Add(31 * time.Minute)
	if !h.runner.backstop("acme/app") {
		t.Fatal("the backstop didn't start again after a kick")
	}
}

// A page visit starts a stopped backstop again, with one run; a visit to a
// repository whose backstop runs reads nothing and runs nothing (#4515).
func TestVisitStartsAStoppedBackstopAgain(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.addLauncher("l-builder00001", "acme/app", launcher.RoleBuilder)
	h.loopOnly(t)
	h.runner.Delivered("acme/app")
	h.runner.backstop("acme/app")
	h.idle(t)

	// Running backstop: a visit does nothing.
	h.clock.Add(time.Hour)
	before := h.calls.Load()
	h.runner.Visited("acme/app")
	h.idle(t)
	if n := h.calls.Load(); n != before {
		t.Fatalf("a visit to a running repository made %d reads", n-before)
	}

	// Stopped: a visit runs it once and starts the backstop again.
	h.clock.Add(StopAfter)
	if h.runner.backstop("acme/app") {
		t.Fatal("the backstop ran after 7 quiet days")
	}
	h.runner.Visited("acme/app")
	waitFor(t, func() bool { return h.calls.Load() > before })
	h.idle(t)
	once := h.calls.Load()
	h.runner.Visited("acme/app") // running again: nothing more
	h.idle(t)
	if h.calls.Load() != once {
		t.Fatal("a second visit ran the repository again")
	}
	h.clock.Add(31 * time.Minute)
	if !h.runner.backstop("acme/app") {
		t.Fatal("the backstop didn't start again after a visit")
	}
}

// A visit to a repository nobody has a pace for makes no pace (the pace
// stays bounded, maxPaced).
func TestVisitMakesNoPace(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.loopOnly(t)
	h.runner.Visited("acme/unknown")
	h.runner.mu.Lock()
	n := len(h.runner.paces)
	h.runner.mu.Unlock()
	if n != 0 {
		t.Fatalf("a visit made %d paces, want none", n)
	}
}

// The loop's tick runs each repository at its own pace (#3465): one whose
// deliveries arrive isn't run every minute, one with none is.
func TestLoopTickFollowsEachRepositorysPace(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.addLauncher("l-builder00001", "acme/live", launcher.RoleBuilder)
	h.addLauncher("l-builder00002", "acme/silent", launcher.RoleBuilder)
	var mu sync.Mutex
	ran := map[string]int{}
	h.runner.RepoFacts = func(_ context.Context, repo string) (RepoFacts, error) {
		mu.Lock()
		ran[repo]++
		mu.Unlock()
		return RepoFacts{Repo: repo, AgentPulls: 1}, nil // both busy
	}
	count := func(repo string) int {
		mu.Lock()
		defer mu.Unlock()
		return ran[repo]
	}
	h.runner.second = time.Millisecond // a 60 ms minute
	h.runner.Delivered("acme/live")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		h.runner.Loop(ctx, func(context.Context) []string { return []string{"acme/live", "acme/silent"} })
		close(done)
	}()
	defer func() { cancel(); <-done }()
	// The first tick after start runs both.
	waitFor(t, func() bool { return count("acme/live") == 1 && count("acme/silent") == 1 })
	for i := 2; i <= 6; i++ { // five more minutes, deliveries arriving for acme/live only
		h.clock.Add(time.Minute)
		h.runner.Delivered("acme/live")
		waitFor(t, func() bool { return count("acme/silent") >= i })
	}
	// Between two runs of acme/silent a whole loop minute passed, so
	// acme/live's tick came at each of those minutes too.
	if n := count("acme/live"); n != 1 {
		t.Fatalf("acme/live ran %d times in 5 minutes while deliveries arrived, want once", n)
	}
}

func TestRunWakesWhenAStartGoesSilent(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.addLauncher("l-builder00001", "acme/app", launcher.RoleReviewer)
	h.loopOnly(t)
	h.addStart("s-1", "l-builder00001", launcher.RoleReviewer, 3*time.Minute, launcher.ResultSent)
	h.run()
	h.runner.mu.Lock()
	w := h.runner.wakes["acme/app"]
	h.runner.mu.Unlock()
	if w == nil {
		t.Fatal("no wake-up was set for when the running start goes silent")
	}
	if want := h.clock.Now().Add(-3*time.Minute + time.Minute + CallInWindow); w.at.Before(want) || w.at.After(want.Add(wakeSpread)) {
		t.Fatalf("wake at %v, want about %v", w.at, want)
	}
}
