package dispatch

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/launcher"
)

// #373: a launcher that answered failed is backed off like a limited one,
// so it can't use the day's budget in minutes: the next run uses another
// launcher of the same role, and with no other, nothing starts.
func TestRunBacksOffFailedLaunchers(t *testing.T) {
	h := newHarness(t)
	h.addLauncher("l-builder0000a", "acme/app", launcher.RoleBuilder)
	h.addLauncher("l-builder0000b", "acme/app", launcher.RoleBuilder)
	// Three failed answers in a row from A; B started more recently, so A
	// (the older last start) would go first if failing didn't count.
	for i, ago := range []time.Duration{3 * time.Minute, 2 * time.Minute, time.Minute} {
		h.addStart(fmt.Sprintf("s-00000000f%d", i), "l-builder0000a", launcher.RoleBuilder, ago, launcher.ResultFailed)
	}
	h.addStart("s-00000000b1", "l-builder0000b", launcher.RoleBuilder, 10*time.Minute, launcher.ResultSent)
	h.freeTask()
	h.run()
	if made := h.store.made(4); len(made) != 1 || made[0].LauncherID != "l-builder0000b" {
		t.Fatalf("picked: %+v, want B", made)
	}

	// A launcher that answers failed is tried again after a short, growing
	// wait (FailWait), not after the full hour, and its streak is read back
	// from the saved starts.
	h2 := newHarness(t)
	h2.addLauncher("l-builder0000c", "acme/app", launcher.RoleBuilder)
	h2.kind.answer("l-builder0000c", launcher.Outcome{Result: launcher.ResultFailed, Detail: "500"})
	h2.freeTask()
	h2.run()
	h2.clock.Add(time.Minute)
	h2.run()
	if n := len(h2.kind.Calls()); n != 1 {
		t.Fatalf("%d starts sent to a failing connection within its first wait, want 1", n)
	}
	for i, wait := range []time.Duration{FailWait(1), FailWait(2), FailWait(3), FailWait(4)} {
		// Just before the wait ends: still held. Then it ends: tried again.
		h2.clock.Add(wait - time.Minute - time.Second)
		h2.run()
		if n := len(h2.kind.Calls()); n != i+1 {
			t.Fatalf("after failure %d: %d starts before its wait of %v ended, want %d", i+1, n, wait, i+1)
		}
		h2.clock.Add(time.Second + time.Minute) // past the wait, counted from the answer
		h2.run()
		if n := len(h2.kind.Calls()); n != i+2 {
			t.Fatalf("after failure %d: %d starts once %v passed, want %d", i+1, n, wait, i+2)
		}
		h2.clock.Add(time.Minute)
	}
}

// The waits grow 2, 5, 15 minutes, then the full hour, and a failing
// launcher uses only four starts in its first half hour of failing.
func TestFailWaitGrows(t *testing.T) {
	t.Parallel()
	want := []time.Duration{2 * time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour, time.Hour}
	for i, w := range want {
		if got := FailWait(i + 1); got != w {
			t.Errorf("FailWait(%d) = %v, want %v", i+1, got, w)
		}
	}
	if FailWait(1)+FailWait(2)+FailWait(3) > 30*time.Minute {
		t.Error("the first three waits are over half an hour")
	}
}

// A launcher failing for a day is tried once per wait, never faster: the
// day's start budget can't drain in minutes (fake clock).
func TestFailingLauncherDoesNotDrainTheBudget(t *testing.T) {
	h := newHarness(t)
	h.addLauncher("l-builder0000d", "acme/app", launcher.RoleBuilder)
	h.kind.answer("l-builder0000d", launcher.Outcome{Result: launcher.ResultFailed, Detail: "500"})
	h.freeTask()
	h.run()
	for i := 0; i < 30; i++ { // every minute for half an hour
		h.clock.Add(time.Minute)
		h.run()
	}
	// At 0, 2, 7 and 22 minutes; the next is an hour after that.
	if n := len(h.kind.Calls()); n != 4 {
		t.Fatalf("%d starts in half an hour of failing, want 4", n)
	}
}

// A Test that passes lifts the hold at once: a sent start after the failed
// ones.
func TestPassingTestLiftsFailedHold(t *testing.T) {
	h := newHarness(t)
	h.addLauncher("l-builder0000e", "acme/app", launcher.RoleBuilder)
	for i, ago := range []time.Duration{3 * time.Minute, 2 * time.Minute, time.Minute} {
		h.addStart(fmt.Sprintf("s-00000000e%d", i), "l-builder0000e", launcher.RoleBuilder, ago, launcher.ResultFailed)
	}
	now := h.clock.Now()
	p := h.runner.newPool("acme/app", h.store.launchers, h.store.starts, now)
	if p.slots[0].ok(launcher.RoleBuilder, now) {
		t.Fatal("a connection that just failed three times isn't held back")
	}
	h.addStart("s-00000000e9", "l-builder0000e", launcher.RoleBuilder, 0, launcher.ResultSent)
	p = h.runner.newPool("acme/app", h.store.launchers, h.store.starts, now)
	if !p.slots[0].ok(launcher.RoleBuilder, now) {
		t.Fatal("a passing start didn't lift the failed hold")
	}
}

// A run that fails says what it couldn't do, then ": <cause>", with the
// cause kept for errors.Is.
func TestRunErrorNamesTheCause(t *testing.T) {
	h := newHarness(t)
	h.addLauncher("l-builder00001", "acme/app", launcher.RoleBuilder)
	cause := errors.New("rate limited")
	h.runner.RepoFacts = func(context.Context, string) (RepoFacts, error) { return RepoFacts{}, cause }
	err := h.runner.Run(context.Background(), "acme/app")
	if err == nil || err.Error() != "Couldn't read the facts of acme/app: rate limited" || !errors.Is(err, cause) {
		t.Fatalf("Run: %v; want \"Couldn't read the facts of acme/app: rate limited\" wrapping the cause", err)
	}
}
