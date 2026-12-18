package dispatch

import (
	"fmt"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/launcher"
)

func TestRunStartsNothingWhilePaused(t *testing.T) {
	h := newHarness(t)
	h.addLauncher("l-builder00001", "acme/app", launcher.RoleBuilder)
	h.freeTask()
	paused := true
	h.runner.Hold = func(repo string) (string, HoldCode) {
		if paused && repo == "acme/app" {
			return "Starting agents is paused for acme/app.", HoldPaused
		}
		return "", ""
	}
	h.run()
	if len(h.kind.Calls()) != 0 || h.calls.Load() != 0 || len(h.store.made(0)) != 0 {
		t.Fatal("a paused repository got a start, or its facts were read")
	}
	held := h.runner.Held("acme/app")
	if len(held) != 1 || !strings.Contains(held[0].Why, "Starting agents is paused for acme/app") {
		t.Fatalf("held %+v, want the pause", held)
	}
	paused = false
	h.run()
	if len(h.kind.Calls()) != 1 {
		t.Fatal("no start once resumed")
	}
}

// The pause is checked before each start: a pause made during a run stops
// that run's later starts.
func TestRunStopsWhenPausedMidRun(t *testing.T) {
	h := newHarness(t)
	h.addLauncher("l-builder00001", "acme/app", launcher.RoleBuilder)
	h.addLauncher("l-reviewer0001", "acme/app", launcher.RoleReviewer)
	h.freeTask()
	h.facts.WaitingReview = []PRHead{{PR: 10, Head: "abc123"}}
	h.run()
	want := len(h.kind.Calls())
	if want < 2 {
		t.Fatalf("%d starts without a pause; the test needs a run that starts at least 2", want)
	}

	h2 := newHarness(t)
	h2.addLauncher("l-builder00001", "acme/app", launcher.RoleBuilder)
	h2.addLauncher("l-reviewer0001", "acme/app", launcher.RoleReviewer)
	h2.freeTask()
	h2.facts.WaitingReview = []PRHead{{PR: 10, Head: "abc123"}}
	h2.runner.Hold = func(string) (string, HoldCode) { // paused after the first start
		if len(h2.kind.Calls()) > 0 {
			return "Starting agents is paused for acme/app.", HoldPaused
		}
		return "", ""
	}
	h2.run()
	if n := len(h2.kind.Calls()); n != 1 {
		t.Fatalf("%d starts, want 1 (the pause stops the rest)", n)
	}
	held := h2.runner.Held("acme/app")
	if len(held) == 0 || !strings.Contains(fmt.Sprint(held), "Starting agents is paused for acme/app") {
		t.Fatalf("held %+v, want the pause", held)
	}
}
