package dispatch

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// planBase is base with the planner at questions_and_plans and one issue
// whose plan label an account with write access added an hour ago.
func planBase() Facts {
	f := base()
	f.Launchers[RolePlanner] = 1
	f.PlannerLevel = "questions_and_plans"
	f.Plans = []PlannerQuestion{{Ref: "#12", At: ago(time.Hour)}}
	f.FreeTasks = f.PaceTarget // enough runway: no runway start
	return f
}

func planStart(task string, at time.Time) Start {
	return Start{ID: "s-plan" + task, Role: RolePlanner, Rule: RulePlan, Task: task, Head: task, At: at, Ended: true}
}

// Rule 3b for plans: one plan start per issue and time its plan label was
// added, at most one per issue per day, inside planner_daily, read from the
// start records so a restart never repeats one.
func TestDecidePlan(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		edit func(*Facts)
		want string // the task planned, "" for none
		held string
	}{
		{name: "a plan label starts a planner", edit: func(f *Facts) {}, want: "#12"},
		{name: "all plans too", edit: func(f *Facts) { f.PlannerLevel = "all" }, want: "#12"},
		{name: "questions alone plans nothing", edit: func(f *Facts) { f.PlannerLevel = "questions" }},
		{name: "off plans nothing", edit: func(f *Facts) { f.PlannerLevel = "off" }},
		{name: "unread plans start nothing", edit: func(f *Facts) { f.PlansUnread = true }, held: "Couldn't read which issues wait for the planner to plan them"},
		{name: "a plan start since the label was added: none again", edit: func(f *Facts) {
			f.Starts = []Start{planStart("#12", ago(30*time.Minute))}
		}},
		{name: "re-added within a day of the last plan start: waits", edit: func(f *Facts) {
			f.Starts = []Start{planStart("#12", ago(20*time.Hour))}
		}},
		{name: "re-added a day after the last plan start: plans again", edit: func(f *Facts) {
			f.PlanStarts = []Start{planStart("#12", ago(30*time.Hour))}
			f.PlanStartsFrom = ago(40 * time.Hour)
		}, want: "#12"},
		{name: "an old label already planned (an older start record): none", edit: func(f *Facts) {
			f.Plans[0].At = ago(72 * time.Hour)
			f.PlanStarts = []Start{planStart("#12", ago(48*time.Hour))}
			f.PlanStartsFrom = ago(72 * time.Hour)
		}},
		{name: "an old label never planned: plans", edit: func(f *Facts) {
			f.Plans[0].At = ago(72 * time.Hour)
			f.PlanStartsFrom = ago(72 * time.Hour)
		}, want: "#12"},
		{name: "an old label whose starts couldn't be read: none", edit: func(f *Facts) {
			f.Plans[0].At = ago(72 * time.Hour)
		}},
		{name: "a label older than the starts read: none", edit: func(f *Facts) {
			f.Plans[0].At = ago(72 * time.Hour)
			f.PlanStartsFrom = ago(50 * time.Hour)
		}},
		{name: "question starts don't stop a plan", edit: func(f *Facts) {
			f.Starts = []Start{plannerStart("#12", ago(30*time.Minute))}
		}, want: "#12"},
		{name: "a running planner makes the plan wait", edit: func(f *Facts) {
			f.Starts = []Start{{ID: "s-run", Role: RolePlanner, Rule: RulePlanner, Task: "#7", At: ago(5 * time.Minute)}}
		}, held: "A planner is already working on #7"},
		{name: "a running plan makes a question wait", edit: func(f *Facts) {
			f.Questions = []PlannerQuestion{{Ref: "#7", At: ago(time.Minute)}}
			f.Starts = []Start{{ID: "s-run", Role: RolePlanner, Rule: RulePlan, Task: "#12", At: ago(5 * time.Minute)}}
		}, held: "A planner is already working on #12"},
		{name: "questions go first", edit: func(f *Facts) {
			f.Questions = []PlannerQuestion{{Ref: "#7", At: ago(time.Minute)}}
		}, want: "question #7"},
		{name: "planner_daily counts question and plan starts", edit: func(f *Facts) {
			f.PlannerDaily = 2
			f.Starts = []Start{plannerStart("#1", ago(5*time.Hour)), planStart("#2", ago(4*time.Hour))}
		}, held: "planning #12 waits"},
		{name: "the label waiting longest first", edit: func(f *Facts) {
			f.Plans = []PlannerQuestion{{Ref: "#14", At: ago(time.Minute)}, {Ref: "#12", At: ago(time.Hour)}}
		}, want: "#12"},
		{name: "main broken plans nothing", edit: func(f *Facts) { f.MainRed = true; f.FixMainHeld = true }, held: "Main is broken"},
		{name: "no connection serving planner says so", edit: func(f *Facts) { f.Launchers[RolePlanner] = 0 }, held: NoPlannerWhy},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := planBase()
			tc.edit(&f)
			got := Decide(f)
			var planned []string
			for _, s := range got.Starts {
				switch s.Rule {
				case RulePlan:
					if s.Role != RolePlanner || s.Head != s.Task || s.PR != 0 || !strings.Contains(s.Reason, s.Task) || !strings.Contains(s.Reason, "plan label") {
						t.Errorf("start = %+v", s)
					}
					planned = append(planned, s.Task)
				case RulePlanner:
					planned = append(planned, "question "+s.Task)
				}
			}
			if want := []string{tc.want}; (tc.want == "" && len(planned) != 0) || (tc.want != "" && !slices.Equal(planned, want)) {
				t.Fatalf("planner starts = %v, want %q (held %+v)", planned, tc.want, got.Held)
			}
			if tc.held != "" {
				found := false
				for _, h := range got.Held {
					found = found || strings.Contains(h.Why, tc.held)
				}
				if !found {
					t.Errorf("held = %+v, want one saying %q", got.Held, tc.held)
				}
			}
		})
	}
}

// A restart reads the start records again: the plan start made for a label
// is never made a second time, however often Decide runs.
func TestDecidePlanOncePerLabel(t *testing.T) {
	t.Parallel()
	f := planBase()
	first := Decide(f)
	if len(first.Starts) != 1 || first.Starts[0].Rule != RulePlan {
		t.Fatalf("starts = %+v", first.Starts)
	}
	s := first.Starts[0]
	f.Starts = []Start{{ID: "s-made", Role: s.Role, Rule: s.Rule, Task: s.Task, Head: s.Head, At: f.Now, Ended: true}}
	for _, later := range []time.Duration{time.Minute, 23 * time.Hour, 25 * time.Hour, 100 * time.Hour} {
		g := f
		g.Now = f.Now.Add(later)
		// After a day the start leaves f.Starts: it is read from the older
		// plan starts instead.
		if later > BudgetWindow {
			g.Starts = nil
			g.PlanStarts = f.Starts
			g.PlanStartsFrom = f.Plans[0].At
		}
		if got := Decide(g); len(got.Starts) != 0 {
			t.Errorf("%v later: starts = %+v", later, got.Starts)
		}
	}
}
