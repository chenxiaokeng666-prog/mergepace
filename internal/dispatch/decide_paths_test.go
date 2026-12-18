package dispatch

import (
	"strings"
	"testing"
	"time"
)

// pathsBase is plannerBase at questions_and_plans with no question waiting
// and one task held for its Paths.
func pathsBase() Facts {
	f := plannerBase()
	f.PlannerLevel = "questions_and_plans"
	f.Questions = nil
	f.PathsHeld = []PlannerQuestion{{Ref: "#12", At: ago(10 * time.Minute)}}
	return f
}

func pathsStarts(f Facts) []StartRequest {
	var out []StartRequest
	for _, s := range Decide(f).Starts {
		if s.Rule == RulePaths {
			out = append(out, s)
		}
	}
	return out
}

func pathsHeldSays(f Facts, want string) bool {
	for _, h := range Decide(f).Held {
		if strings.Contains(h.Why, want) {
			return true
		}
	}
	return false
}

// A held task with no Paths gets exactly one planner start, inside the
// daily limit and the one-at-a-time rule, and questions go first.
func TestDecidePathsStart(t *testing.T) {
	t.Parallel()
	s := pathsStarts(pathsBase())
	if len(s) != 1 || s[0].Role != RolePlanner || s[0].Task != "#12" || s[0].Head != "#12" || !strings.Contains(s[0].Reason, "#12") {
		t.Fatalf("starts = %+v", s)
	}

	// The task waiting longest goes first.
	f := pathsBase()
	f.PathsHeld = []PlannerQuestion{{Ref: "#13", At: ago(time.Minute)}, {Ref: "#12", At: ago(30 * time.Minute)}}
	if s := pathsStarts(f); len(s) != 1 || s[0].Task != "#12" {
		t.Errorf("longest waiting: %+v", s)
	}

	// A question goes first: the paths start waits for the next run.
	f = pathsBase()
	f.Questions = []PlannerQuestion{{Ref: "#7", At: ago(time.Hour)}}
	got := Decide(f)
	if len(pathsStarts(f)) != 0 || len(got.Starts) == 0 || got.Starts[0].Rule != RulePlanner {
		t.Errorf("question first: %+v", got.Starts)
	}

	// One planner at a time.
	f = pathsBase()
	f.Starts = []Start{{ID: "s-run", Role: RolePlanner, Rule: RulePlanner, Task: "#7", At: ago(5 * time.Minute)}}
	if len(pathsStarts(f)) != 0 || !pathsHeldSays(f, "A planner is already working on #7") {
		t.Errorf("one at a time: %+v", Decide(f).Held)
	}

	// The daily limit holds it.
	f = pathsBase()
	f.PlannerDaily = 2
	f.Starts = []Start{plannerStart("#1", ago(5*time.Hour)), plannerStart("#2", ago(4*time.Hour))}
	if len(pathsStarts(f)) != 0 || !pathsHeldSays(f, "working out the files of #12 waits") {
		t.Errorf("daily limit: %+v", Decide(f).Held)
	}
}

// A task whose paths start ended with no Paths gets a second start; one
// still running, or two ended, gets none, and the second hold names it.
func TestDecidePathsRetryOnce(t *testing.T) {
	t.Parallel()
	start := func(id string, ended bool, ago_ time.Duration) Start {
		return Start{ID: id, Role: RolePlanner, Rule: RulePaths, Task: "#12", At: ago(ago_), Ended: ended}
	}
	f := pathsBase()
	f.Starts = []Start{start("s-1", true, time.Hour)}
	if s := pathsStarts(f); len(s) != 1 || s[0].Task != "#12" {
		t.Errorf("second start: %+v", s)
	}
	f.Starts = []Start{start("s-1", false, 5*time.Minute)}
	if s := pathsStarts(f); len(s) != 0 {
		t.Errorf("running: %+v", s)
	}
	f.Starts = []Start{start("s-1", true, 2*time.Hour), start("s-2", true, time.Hour)}
	if s := pathsStarts(f); len(s) != 0 || !pathsHeldSays(f, "The planner couldn't work out #12's files twice: add its Paths line.") {
		t.Errorf("third start: %+v %+v", s, Decide(f).Held)
	}
	// The held task doesn't block another one.
	f.PathsHeld = append(f.PathsHeld, PlannerQuestion{Ref: "#13", At: ago(time.Minute)})
	if s := pathsStarts(f); len(s) != 1 || s[0].Task != "#13" {
		t.Errorf("next task: %+v", s)
	}
	// A task that got its Paths is no longer held, so it isn't picked.
	f = pathsBase()
	f.PathsHeld = nil
	f.Starts = []Start{start("s-1", true, time.Hour)}
	if s := pathsStarts(f); len(s) != 0 {
		t.Errorf("got Paths: %+v", s)
	}
}

// With the planner below questions_and_plans, or no planner launcher, or
// facts that couldn't be read, nothing starts.
func TestDecidePathsNeedsPlanner(t *testing.T) {
	t.Parallel()
	f := pathsBase()
	f.PlannerLevel = "questions"
	if len(pathsStarts(f)) != 0 {
		t.Error("started at questions")
	}
	f = pathsBase()
	f.PlannerLevel = "off"
	if len(pathsStarts(f)) != 0 {
		t.Error("started when off")
	}
	f = pathsBase()
	f.Launchers[RolePlanner] = 0
	if len(pathsStarts(f)) != 0 || !pathsHeldSays(f, NoPlannerWhy) {
		t.Error("started with no launcher")
	}
	f = pathsBase()
	f.PathsHeld, f.PathsUnread = nil, true
	if len(pathsStarts(f)) != 0 || !pathsHeldSays(f, "Couldn't read which tasks wait") {
		t.Errorf("unread: %+v", Decide(f).Held)
	}
	for _, level := range []string{"questions_and_plans", "all"} {
		f = pathsBase()
		f.PlannerLevel = level
		if len(pathsStarts(f)) != 1 {
			t.Errorf("level %s: no start", level)
		}
	}
}
