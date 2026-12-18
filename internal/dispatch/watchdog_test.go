package dispatch

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/launcher"
)

// The watchdog's builder (#3950): a free task waits, no builder works, and
// the one started earlier holds the next back until a merge. With
// WatchdogStart one builder starts anyway, its reason carrying the mark.
func TestDecideWatchdogStart(t *testing.T) {
	t.Parallel()
	f := base()
	f.FreeTask, f.FreeTasks = true, 1
	f.LastMerge = ago(3 * time.Hour)
	f.AgentPulls = 2 // waiting for a review that doesn't come
	// A builder started since the last merge, ended without a task.
	f.Starts = []Start{{ID: "s-00000000b1", Role: RoleBuilder, Rule: RuleNewWork, At: ago(time.Hour), CalledIn: true, LastSeen: ago(55 * time.Minute), Ended: true}}
	d := Decide(f)
	if len(d.Starts) != 0 || !heldHas(d, "the next one waits for a merge") {
		t.Fatalf("without the watchdog: %+v", d)
	}
	f.WatchdogStart = true
	d = Decide(f)
	if len(d.Starts) != 1 || d.Starts[0].Rule != RuleNewWork || d.Starts[0].Role != RoleBuilder {
		t.Fatalf("with the watchdog: starts %+v, held %+v", d.Starts, d.Held)
	}
	if !strings.Contains(d.Starts[0].Reason, WatchdogMark) || !strings.Contains(d.Starts[0].Reason, "Ask Mergepace for your next task.") {
		t.Fatalf("reason %q", d.Starts[0].Reason)
	}
}

// The watchdog's builder never goes past a rule: a pause, the day's
// budget, quiet hours, the pace target, a missing launcher or the code
// host's limit still hold it (fail closed). A red main isn't one of them:
// it stops merges, not work (#3939), and while main is red the pace
// target doesn't grow, which "pace target" covers.
func TestDecideWatchdogStartKeepsTheRules(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string]func(*Facts){
		"paused":                   func(f *Facts) { f.Paused = true },
		"budget":                   func(f *Facts) { f.StartsToday = f.Budget },
		"quiet hours":              func(f *Facts) { f.Usage.QuietUntil = now.Add(time.Hour) },
		"pace target":              func(f *Facts) { f.ActiveAgents = f.PaceTarget },
		"no launcher":              func(f *Facts) { f.Launchers = map[Role]int{RoleReviewer: 1} },
		"code host":                func(f *Facts) { f.CodeHostLow = now.Add(time.Hour) },
		"pace target, main broken": func(f *Facts) { f.MainRed = true; f.FixMainHeld = true; f.ActiveAgents = f.PaceTarget },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := base()
			f.FreeTask, f.FreeTasks = true, 1
			f.WatchdogStart = true
			edit(&f)
			d := Decide(f)
			if len(d.Starts) != 0 || len(d.Held) == 0 {
				t.Fatalf("starts %+v, held %+v", d.Starts, d.Held)
			}
		})
	}
}

// The watchdog's lines go to held once each, with their own reason.
func TestDecideWatchdogHolds(t *testing.T) {
	t.Parallel()
	f := base()
	line := "The last 3 agents started found no task: #12 waits for a.go, held by #40."
	f.WatchdogHolds = []string{line, " ", line}
	d := Decide(f)
	n := 0
	for _, h := range d.Held {
		if h.Why == line {
			n++
			if h.Reason != HeldWatchdog || h.Code != "" {
				t.Fatalf("hold %+v", h)
			}
		}
	}
	if n != 1 || len(d.Held) != 1 {
		t.Fatalf("held %+v, want the line once", d.Held)
	}
}

// A run that starts nothing while a task is free names a reason: one that
// gave none gets NoReasonWhy and is logged as a bug; a notice alone isn't a
// reason. One that named a reason, started something or had no free task
// gets nothing more.
func TestRunNamesASilentRun(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	free := RepoFacts{FreeTask: true}
	silent := func() *heldRun {
		held := h.runner.heldLog("acme/app")
		held.addHold(Hold{Why: "9 of today's 10 starts are used.", Reason: HeldBudgetNear})
		return held
	}
	held := silent()
	h.runner.nameSilentRun("acme/app", Decision{}, free, held)
	if !held.named() || held.codes[NoReasonWhy].Reason != HeldNoReason {
		t.Fatalf("held %+v", held.now)
	}
	if !strings.Contains(h.logs.String(), "named no reason") || !strings.Contains(h.logs.String(), "level=ERROR") {
		t.Fatalf("logs: %s", h.logs.String())
	}
	for name, c := range map[string]struct {
		d     Decision
		f     RepoFacts
		named bool
	}{
		"named":   {f: free, named: true},
		"started": {d: Decision{Starts: []StartRequest{{Role: RoleBuilder, Rule: RuleNewWork}}}, f: free},
		"no task": {f: RepoFacts{}},
	} {
		held := silent()
		if c.named {
			held.addHold(Hold{Why: "Enough agents are working or starting (2, target 2): no new builder is started."})
		}
		h.runner.nameSilentRun("acme/app", c.d, c.f, held)
		if _, ok := held.now[NoReasonWhy]; ok {
			t.Fatalf("%s: held %+v", name, held.now)
		}
	}
}

// A run whose facts can't be read starts nothing and says so in held
// (#3950): Mergepace's own budget at the code host when that is low, with
// when it resets, else that the repository couldn't be read.
func TestRunFactsUnreadIsHeld(t *testing.T) {
	t.Parallel()
	for _, low := range []bool{false, true} {
		h := newHarness(t)
		h.addLauncher("l-builder00001", "acme/app", launcher.RoleBuilder)
		until := h.clock.Now().Add(20 * time.Minute)
		h.runner.RepoFacts = func(context.Context, string) (RepoFacts, error) {
			return RepoFacts{}, errors.New("the code host's rate limit is used up")
		}
		h.runner.CodeHostLow = func(string) (time.Time, bool) { return until, low }
		if err := h.runner.Run(context.Background(), "acme/app"); err == nil {
			t.Fatal("the run didn't fail")
		}
		held := h.runner.Held("acme/app")
		if len(held) != 1 || len(h.kind.Calls()) != 0 {
			t.Fatalf("low %v: held %+v", low, held)
		}
		if low {
			if held[0].Code != HoldCodeHostLimit || !held[0].Resets.Equal(until) || !strings.Contains(held[0].Why, "low until 12:20 UTC, so it couldn't read acme/app") {
				t.Fatalf("held %+v", held[0])
			}
			continue
		}
		if held[0].Code != HeldFactsUnread || !strings.Contains(held[0].Why, "couldn't read acme/app's pull requests and tasks") {
			t.Fatalf("held %+v", held[0])
		}
	}
}

// The watchdog's builder doesn't pass the tasks held for starts on their
// way (#6034): next_task hands those to no other agent, so it would find
// none. A free task beyond the held ones still starts it.
func TestDecideWatchdogStartSkipsHeldTasks(t *testing.T) {
	t.Parallel()
	f := base()
	f.FreeTask, f.FreeTasks = true, 1
	f.FreeTiers = map[Tier]int{TierStandard: 1}
	f.StartHeld = map[Tier]int{TierStandard: 1}
	f.LastMerge = ago(3 * time.Hour)
	f.WatchdogStart = true
	if d := Decide(f); len(d.Starts) != 0 || !heldHas(d, "hasn't taken one yet") {
		t.Fatalf("every free task held: starts %+v, held %+v", d.Starts, d.Held)
	}
	f.FreeTasks, f.FreeTiers = 2, map[Tier]int{TierStandard: 2}
	if d := Decide(f); len(d.Starts) != 1 {
		t.Fatalf("one free task not held: starts %+v, held %+v", d.Starts, d.Held)
	}
}

// A task next_task wouldn't hand out (files, After:) isn't free, and a
// strong-only task with only standard launchers gets no start, a strong
// one gets a strong launcher (#6034).
func TestDecideNoBuilderStartForStrongTaskWithoutLauncher(t *testing.T) {
	t.Parallel()
	f := base()
	f.FreeTask, f.FreeTasks = true, 1
	f.FreeTaskTier = TierStrong
	f.FreeTiers = map[Tier]int{TierStrong: 1}
	f.LauncherTiers = map[Role]map[Tier]int{RoleBuilder: {TierStandard: 1}}
	if d := Decide(f); len(d.Starts) != 0 {
		t.Fatalf("standard launcher only: %+v", d.Starts)
	}
	f.LauncherTiers = map[Role]map[Tier]int{RoleBuilder: {TierStandard: 1, TierStrong: 1}}
	d := Decide(f)
	if len(d.Starts) != 1 || d.Starts[0].LauncherTier != TierStrong {
		t.Fatalf("strong launcher free: %+v", d.Starts)
	}
	g := base() // nothing startable: files or After: hold every ready task
	g.FreeTask, g.NothingStartable = false, "Nothing to start: 2 tasks wait for files of PR #1."
	if d := Decide(g); len(d.Starts) != 0 {
		t.Fatalf("nothing startable: %+v", d.Starts)
	}
}
