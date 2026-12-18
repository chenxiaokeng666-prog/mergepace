package dispatch

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/launcher"
)

func TestRunSkipsLaunchersThatCantStart(t *testing.T) {
	h := newHarness(t)
	h.kind.Limit = 5
	h.addLauncher("l-paused000001", "acme/app", launcher.RoleBuilder).Paused = true
	h.addLauncher("l-broken000001", "acme/app", launcher.RoleBuilder).Broken = "3 starts in a row never called in"
	h.addLauncher("l-unknownkind1", "acme/app", launcher.RoleBuilder).Kind = "nothing"
	h.addLauncher("l-nearlimit001", "acme/app", launcher.RoleBuilder)
	h.addLauncher("l-ok0000000001", "acme/app", launcher.RoleBuilder)
	// 3 starts in the last hour: within 2 of the limit of 5.
	for i := 0; i < 3; i++ {
		h.addStart(fmt.Sprintf("s-00000000n%d", i), "l-nearlimit001", launcher.RoleBuilder, time.Duration(20+i)*time.Minute, launcher.ResultSent)
	}
	// 2 starts in the last hour, a failed one just over an hour ago (it no
	// longer holds the launcher back) and an older one.
	h.addStart("s-00000000o1", "l-ok0000000001", launcher.RoleBuilder, 15*time.Minute, launcher.ResultSent)
	h.addStart("s-00000000o2", "l-ok0000000001", launcher.RoleBuilder, 16*time.Minute, launcher.ResultPending)
	h.addStart("s-00000000o3", "l-ok0000000001", launcher.RoleBuilder, 61*time.Minute, launcher.ResultFailed)
	h.addStart("s-00000000o4", "l-ok0000000001", launcher.RoleBuilder, 2*time.Hour, launcher.ResultSent)
	h.freeTask()
	h.run()
	made := h.store.made(7)
	if len(made) != 1 || made[0].LauncherID != "l-ok0000000001" {
		t.Fatalf("picked: %+v", made)
	}
	// Now the last one is near its limit too: nothing can start, and the
	// repository's facts aren't even read.
	calls := h.calls.Load()
	h.clock.Add(time.Minute)
	h.run()
	if len(h.store.made(7)) != 1 || h.calls.Load() != calls {
		t.Fatal("started, or read the facts, with no usable connection")
	}
	if !strings.Contains(h.logs.String(), "no connection is working") {
		t.Fatalf("no reason logged:\n%s", h.logs.String())
	}
}

func TestRunOrgLauncherBrokenStateIsShared(t *testing.T) {
	t.Parallel()
	h, lf := levelHarness(t)
	var seen []events.Event
	var mu sync.Mutex
	h.runner.Events = &events.Log{OnAdd: func(e events.Event) {
		if e.Kind == events.LauncherBroken || e.Kind == events.LauncherFixed {
			mu.Lock()
			seen = append(seen, e)
			mu.Unlock()
		}
	}}
	// Its last 3 starts, in three repositories, never called in.
	h.addRepoStart("s-00000000w1", "acme/web", "l-org000000001", 3*time.Hour, launcher.ResultSent, false)
	h.addRepoStart("s-00000000a1", "acme/api", "l-org000000001", 2*time.Hour, launcher.ResultSent, false)
	h.addRepoStart("s-00000000b1", "acme/app", "l-org000000001", time.Hour, launcher.ResultSent, false)
	h.freeTask()
	h.runRepo("acme/app")
	if made := h.store.made(3); len(made) != 0 {
		t.Fatalf("started through a broken connection: %+v", made)
	}
	got, _ := lf.LaunchersInForce(context.Background(), "acme/new")
	if len(got) != 1 || got[0].Broken != launcher.BrokenReason {
		t.Fatalf("not saved broken for every repository: %+v", got)
	}
	mu.Lock()
	if len(seen) != 1 || seen[0].Kind != events.LauncherBroken || seen[0].Repo != "acme/app" || !strings.Contains(seen[0].Detail, "organization") {
		t.Fatalf("events: %+v", seen)
	}
	mu.Unlock()
	// Another repository's run sees it broken and starts nothing.
	h.runRepo("acme/new")
	if made := h.store.made(3); len(made) != 0 {
		t.Fatalf("another repository started through it: %+v", made)
	}
	// A Test start that called in, in any repository, makes it work again
	// for all of them.
	h.store.mu.Lock()
	at := h.clock.Now().Add(-time.Minute)
	h.store.starts = append(h.store.starts, launcher.Start{ID: "s-00000000t1", Repo: "acme/web", LauncherID: "l-org000000001",
		Role: launcher.RoleBuilder, Rule: launcher.TestRule, At: at, CalledIn: at.Add(30 * time.Second), Result: launcher.ResultSent})
	h.store.mu.Unlock()
	h.runRepo("acme/new")
	if made := h.store.made(4); len(made) != 1 || made[0].Repo != "acme/new" {
		t.Fatalf("starts once it works again: %+v", made)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 2 || seen[1].Kind != events.LauncherFixed {
		t.Fatalf("events: %+v", seen)
	}
}

// A start whose outcome says why the launcher can't work (Outcome.Broken)
// marks that launcher broken with that reason, says so in the events, and
// no more starts go through it.
func TestRunMarksLauncherBrokenWhenTheKindSaysSo(t *testing.T) {
	h := newHarness(t)
	h.runner.Events = &events.Log{}
	h.addLauncher("l-builder0000a", "acme/app", launcher.RoleBuilder)
	const why = "Mergepace can't manage labels here yet: turn on Issues: write (Setup, Optional)."
	h.kind.answer("l-builder0000a", launcher.Outcome{Result: launcher.ResultFailed, Detail: why, Broken: why})
	h.freeTask()
	h.run()
	if n := len(h.kind.Calls()); n != 1 {
		t.Fatalf("%d starts, want 1", n)
	}
	ls, _ := h.store.RepoLaunchers(context.Background(), "acme/app")
	if len(ls) != 1 || ls[0].Broken != why {
		t.Fatalf("broken = %q, want %q", ls[0].Broken, why)
	}
	var said bool
	for _, e := range h.runner.Events.Recent("acme/app", events.KeepPerRepo) {
		said = said || (e.Kind == events.LauncherBroken && strings.Contains(e.Detail, "Issues: write"))
	}
	if !said {
		t.Fatal("no connection_broken event")
	}
	h.clock.Add(LimitWindow)
	h.run()
	if n := len(h.kind.Calls()); n != 1 {
		t.Fatalf("%d starts after it was marked broken, want 1", n)
	}
}
