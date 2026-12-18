package dispatch

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/prompts"
)

func (h *harness) press() SetupResult {
	h.t.Helper()
	res, err := h.runner.StartSetup(context.Background(), "acme/app")
	if err != nil {
		h.t.Fatal(err)
	}
	return res
}

// Pressing the button records one improver start with rule setup and sends
// it through the connection.
func TestStartSetupRecordsOneImproverStart(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.addLauncher("l-improver0001", "acme/app", launcher.RoleImprover)
	h.kind.answer("l-improver0001", launcher.Outcome{Result: launcher.ResultSent, RunID: "run-1"})
	res := h.press()
	if res.Status != SetupStarted || res.StartID == "" {
		t.Fatalf("answer %+v, want started", res)
	}
	made := h.store.made(0)
	if len(made) != 1 {
		t.Fatalf("starts recorded: %+v", made)
	}
	s := made[0]
	if s.Role != launcher.RoleImprover || s.Rule != "setup" || s.ID != res.StartID || s.Result != launcher.ResultSent || !s.At.Equal(start0) {
		t.Fatalf("start recorded: %+v", s)
	}
	if got := len(h.kind.Calls()); got != 1 {
		t.Fatalf("%d starts sent, want 1", got)
	}
	if len(h.kind.notRecorded) != 0 {
		t.Fatalf("sent before being recorded: %v", h.kind.notRecorded)
	}
}

// A second press while the first run works starts nothing; once the run
// ended, a press starts again. Decided from the saved starts.
func TestStartSetupOneAtATime(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.addLauncher("l-improver0001", "acme/app", launcher.RoleImprover)
	h.kind.answer("l-improver0001", launcher.Outcome{Result: launcher.ResultSent})
	if res := h.press(); res.Status != SetupStarted {
		t.Fatalf("first press: %+v", res)
	}
	h.clock.Add(time.Minute)
	if res := h.press(); res.Status != SetupIsWorking {
		t.Fatalf("second press: %+v, want working", res)
	}
	if got := len(h.store.made(0)); got != 1 {
		t.Fatalf("%d starts recorded, want 1", got)
	}
	h.store.mu.Lock()
	h.store.starts[0].Ended = h.clock.Now()
	h.store.mu.Unlock()
	if res := h.press(); res.Status != SetupStarted {
		t.Fatalf("press after the run ended: %+v", res)
	}
}

// At the day's budget nothing starts, and the answer says when the next
// start is allowed.
func TestStartSetupAtTheDaysBudget(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.addLauncher("l-improver0001", "acme/app", launcher.RoleImprover)
	h.facts.DailyStarts = 2
	h.addStart("s-old000000a", "l-improver0001", launcher.RoleBuilder, 3*time.Hour, launcher.ResultSent)
	h.addStart("s-old000000b", "l-improver0001", launcher.RoleBuilder, 2*time.Hour, launcher.ResultSent)
	res := h.press()
	want := start0.Add(-3 * time.Hour).Add(BudgetWindow)
	if res.Status != SetupBudget || !res.Next.Equal(want) {
		t.Fatalf("answer %+v, want budget with next %v", res, want)
	}
	if got := len(h.store.made(2)); got != 0 {
		t.Fatalf("%d starts made at the budget", got)
	}
	// A day later the old starts have left the window.
	h.clock.Add(BudgetWindow)
	if res := h.press(); res.Status != SetupStarted {
		t.Fatalf("a day later: %+v", res)
	}
}

// Without a connection for the improver role, paused, or with the lock
// held elsewhere, nothing starts and the answer says which.
func TestStartSetupRefusals(t *testing.T) {
	t.Parallel()
	t.Run("no improver connection", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		h.addLauncher("l-builder00001", "acme/app", launcher.RoleBuilder)
		if res := h.press(); res.Status != SetupNoConnection {
			t.Fatalf("answer %+v", res)
		}
		if len(h.store.made(0)) != 0 || len(h.kind.Calls()) != 0 {
			t.Fatal("something started")
		}
	})
	t.Run("paused", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		h.addLauncher("l-improver0001", "acme/app", launcher.RoleImprover)
		h.runner.Hold = func(string) (string, HoldCode) { return "Starts are paused.", "" }
		res := h.press()
		if res.Status != SetupPaused || res.Detail != "Starts are paused." {
			t.Fatalf("answer %+v", res)
		}
		if len(h.store.made(0)) != 0 {
			t.Fatal("something started")
		}
	})
	t.Run("lock held", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		h.addLauncher("l-improver0001", "acme/app", launcher.RoleImprover)
		h.store.locked = map[string]bool{"acme/app": true}
		if res := h.press(); res.Status != SetupBusy {
			t.Fatalf("answer %+v", res)
		}
		if len(h.store.made(0)) != 0 {
			t.Fatal("something started")
		}
	})
	t.Run("the connection refuses", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		h.addLauncher("l-improver0001", "acme/app", launcher.RoleImprover)
		h.kind.answer("l-improver0001", launcher.Outcome{Result: launcher.ResultFailed, Detail: "no"})
		if res := h.press(); res.Status != SetupNotStarted || res.Detail == "" {
			t.Fatalf("answer %+v", res)
		}
	})
}

// The dispatcher never makes this start by itself.
func TestRunNeverStartsSetup(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.addLauncher("l-improver0001", "acme/app", launcher.RoleImprover)
	h.facts = RepoFacts{ImproverMergedAt: start0.Add(-time.Hour)}
	h.runner.Run(context.Background(), "acme/app")
	for _, s := range h.store.made(0) {
		if s.Rule == "setup" {
			t.Fatalf("the dispatcher started a setup run: %+v", s)
		}
	}
}

func TestSetupNext(t *testing.T) {
	t.Parallel()
	a, b := start0, start0.Add(time.Hour)
	if n, unk := SetupNext([]time.Time{b, a}, 2, 2); !n.Equal(a.Add(BudgetWindow)) || unk {
		t.Fatalf("got %v %v", n, unk)
	}
	if n, _ := SetupNext([]time.Time{a}, 1, 2); !n.IsZero() {
		t.Fatalf("room left, got %v", n)
	}
	if _, unk := SetupNext(nil, 3, 2); !unk {
		t.Fatal("unknown times should say so")
	}
}

func TestRuleSetupIsThePromptsRule(t *testing.T) {
	t.Parallel()
	if string(RuleSetup) != prompts.SetupRule {
		t.Fatalf("RuleSetup %q, prompts.SetupRule %q", RuleSetup, prompts.SetupRule)
	}
}
