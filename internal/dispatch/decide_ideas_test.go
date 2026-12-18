package dispatch

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func ideaBase() Facts {
	f := base()
	f.Launchers[RolePlanner] = 1
	f.PlannerLevel = "all"
	f.IdeasLevel = "decide"
	f.Ideas = []PlannerQuestion{{Ref: "#40", At: ago(time.Hour)}}
	f.FreeTasks = f.PaceTarget // enough runway: no runway start
	return f
}

func ideaStart(task string, at time.Time) Start {
	return Start{ID: "s-idea" + task, Role: RolePlanner, Rule: RuleIdea, Task: task, Head: task, At: at, Ended: true}
}

// Rule 3b for ideas (#2651): with ideas at decide and the planner at all,
// one planner start per idea issue an account with write access labelled,
// after questions and plans and before follow-ups, inside planner_daily,
// read from the start records so a restart never repeats one.
func TestDecideIdeas(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		edit func(*Facts)
		want string // the planner start made: "#N" for an idea, "question #N", "plan #N", "follow-ups #N"; "" for none
		held string
	}{
		{name: "an idea starts a planner", edit: func(f *Facts) {}, want: "#40"},
		{name: "ideas ask starts none", edit: func(f *Facts) { f.IdeasLevel = "ask" }},
		{name: "an ideas setting not set starts none", edit: func(f *Facts) { f.IdeasLevel = "" }},
		{name: "an ideas setting not known starts none", edit: func(f *Facts) { f.IdeasLevel = "everyone" }},
		{name: "decide with the setting written loosely starts", edit: func(f *Facts) { f.IdeasLevel = " Decide " }, want: "#40"},
		{name: "questions and plans starts none", edit: func(f *Facts) { f.PlannerLevel = "questions_and_plans" }},
		{name: "questions starts none", edit: func(f *Facts) { f.PlannerLevel = "questions" }},
		{name: "off starts none", edit: func(f *Facts) { f.PlannerLevel = "off" }},
		{name: "a planner setting not known starts none", edit: func(f *Facts) { f.PlannerLevel = "everything!" }},
		{name: "unread ideas start nothing", edit: func(f *Facts) {
			f.Ideas = nil
			f.IdeasUnread = true
		}, held: "Couldn't read which idea issues wait for the planner"},
		{name: "unread ideas hold follow-ups", edit: func(f *Facts) {
			f.IdeasUnread = true
			f.FollowUps = []PlannerQuestion{{Ref: "#30", At: ago(time.Hour)}}
		}, held: "Couldn't read which idea issues wait for the planner"},
		{name: "unread ideas at ask hold nothing", edit: func(f *Facts) {
			f.IdeasLevel = "ask"
			f.IdeasUnread = true
			f.FollowUps = []PlannerQuestion{{Ref: "#30", At: ago(time.Hour)}}
		}, want: "follow-ups #30"},
		{name: "unread ideas still let a question go", edit: func(f *Facts) {
			f.IdeasUnread = true
			f.Questions = []PlannerQuestion{{Ref: "#7", At: ago(time.Minute)}}
		}, want: "question #7"},
		{name: "already started for: none again", edit: func(f *Facts) {
			f.Starts = []Start{ideaStart("#40", ago(30*time.Minute))}
		}},
		{name: "started for before the label was added again: none again", edit: func(f *Facts) {
			f.Starts = []Start{ideaStart("#40", ago(2*time.Hour))}
		}},
		{name: "started for long ago (an older start record): none again", edit: func(f *Facts) {
			f.Ideas[0].At = ago(72 * time.Hour)
			f.IdeaStarts = []Start{ideaStart("#40", ago(70*time.Hour))}
			f.IdeaStartsFrom = ago(72 * time.Hour)
		}},
		{name: "an old idea never started for: starts", edit: func(f *Facts) {
			f.Ideas[0].At = ago(72 * time.Hour)
			f.IdeaStartsFrom = ago(72 * time.Hour)
		}, want: "#40"},
		{name: "an old idea whose starts couldn't be read: none", edit: func(f *Facts) {
			f.Ideas[0].At = ago(72 * time.Hour)
		}},
		{name: "an idea older than the starts read: none", edit: func(f *Facts) {
			f.Ideas[0].At = ago(72 * time.Hour)
			f.IdeaStartsFrom = ago(50 * time.Hour)
		}},
		{name: "another issue's idea start doesn't count", edit: func(f *Facts) {
			f.Starts = []Start{ideaStart("#41", ago(30*time.Minute))}
		}, want: "#40"},
		{name: "a plan start on the same issue doesn't count", edit: func(f *Facts) {
			f.Starts = []Start{planStart("#40", ago(30*time.Minute))}
		}, want: "#40"},
		{name: "an idea start doesn't count as a plan start", edit: func(f *Facts) {
			f.Ideas = nil
			f.Plans = []PlannerQuestion{{Ref: "#40", At: ago(time.Hour)}}
			f.Starts = []Start{ideaStart("#40", ago(30*time.Minute))}
		}, want: "plan #40"},
		{name: "the longest waiting first", edit: func(f *Facts) {
			f.Ideas = []PlannerQuestion{{Ref: "#42", At: ago(time.Minute)}, {Ref: "#40", At: ago(time.Hour)}, {Ref: "#41", At: ago(10 * time.Minute)}}
		}, want: "#40"},
		{name: "questions go first", edit: func(f *Facts) {
			f.Questions = []PlannerQuestion{{Ref: "#7", At: ago(time.Minute)}}
		}, want: "question #7"},
		{name: "plans go first", edit: func(f *Facts) {
			f.Plans = []PlannerQuestion{{Ref: "#12", At: ago(time.Minute)}}
		}, want: "plan #12"},
		{name: "ideas go before follow-ups", edit: func(f *Facts) {
			f.FollowUps = []PlannerQuestion{{Ref: "#30", At: ago(2 * time.Hour)}}
		}, want: "#40"},
		{name: "follow-ups go once every idea has its start", edit: func(f *Facts) {
			f.FollowUps = []PlannerQuestion{{Ref: "#30", At: ago(2 * time.Hour)}}
			f.Starts = []Start{ideaStart("#40", ago(30*time.Minute))}
		}, want: "follow-ups #30"},
		{name: "a running idea planner makes a question wait", edit: func(f *Facts) {
			f.Questions = []PlannerQuestion{{Ref: "#7", At: ago(time.Minute)}}
			f.Starts = []Start{{ID: "s-run", Role: RolePlanner, Rule: RuleIdea, Task: "#39", At: ago(5 * time.Minute)}}
		}, held: "A planner is already working on #39"},
		{name: "planner_daily counts every planner start", edit: func(f *Facts) {
			f.PlannerDaily = 3
			f.Starts = []Start{plannerStart("#1", ago(5*time.Hour)), planStart("#2", ago(4*time.Hour)), followUpStart("#3", ago(3*time.Hour))}
		}, held: "the idea #40 waits"},
		{name: "idea starts count toward planner_daily for questions", edit: func(f *Facts) {
			f.PlannerDaily = 1
			f.Questions = []PlannerQuestion{{Ref: "#7", At: ago(time.Minute)}}
			f.Starts = []Start{ideaStart("#3", ago(3*time.Hour))}
		}, held: "the question on #7 waits"},
		{name: "an idea held by planner_daily holds follow-ups too", edit: func(f *Facts) {
			f.PlannerDaily = 1
			f.FollowUps = []PlannerQuestion{{Ref: "#30", At: ago(2 * time.Hour)}}
			f.Starts = []Start{plannerStart("#1", ago(5*time.Hour))}
		}, held: "the idea #40 waits"},
		{name: "main broken starts none", edit: func(f *Facts) { f.MainRed = true; f.FixMainHeld = true }, held: "Main is broken"},
		{name: "no connection serving planner says so", edit: func(f *Facts) { f.Launchers[RolePlanner] = 0 }, held: NoPlannerWhy},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := ideaBase()
			tc.edit(&f)
			got := Decide(f)
			var made []string
			for _, s := range got.Starts {
				switch s.Rule {
				case RuleIdea:
					if s.Role != RolePlanner || s.Head != s.Task || s.PR != 0 || s.Tier != TierStandard || !strings.Contains(s.Reason, s.Task) || !strings.Contains(s.Reason, "idea") {
						t.Errorf("start = %+v", s)
					}
					made = append(made, s.Task)
				case RuleFollowUps:
					made = append(made, "follow-ups "+s.Task)
				case RulePlan:
					made = append(made, "plan "+s.Task)
				case RulePlanner:
					made = append(made, "question "+s.Task)
				}
			}
			if want := []string{tc.want}; (tc.want == "" && len(made) != 0) || (tc.want != "" && !slices.Equal(made, want)) {
				t.Fatalf("planner starts = %v, want %q (held %+v)", made, tc.want, got.Held)
			}
			if tc.held != "" {
				found := false
				for _, h := range got.Held {
					found = found || strings.Contains(strings.ToLower(h.Why), strings.ToLower(tc.held))
				}
				if !found {
					t.Errorf("held = %+v, want one saying %q", got.Held, tc.held)
				}
			}
		})
	}
}

// A restart reads the start records again: the idea start made for an issue
// is never made a second time, however often Decide runs, and the next idea
// gets its own.
func TestDecideIdeaOncePerIssue(t *testing.T) {
	t.Parallel()
	f := ideaBase()
	first := Decide(f)
	if len(first.Starts) != 1 || first.Starts[0].Rule != RuleIdea || first.Starts[0].Task != "#40" {
		t.Fatalf("starts = %+v", first.Starts)
	}
	s := first.Starts[0]
	f.Starts = []Start{{ID: "s-made", Role: s.Role, Rule: s.Rule, Task: s.Task, Head: s.Head, At: f.Now, Ended: true}}
	for _, later := range []time.Duration{time.Minute, 23 * time.Hour, 25 * time.Hour, 100 * time.Hour} {
		g := f
		g.Now = f.Now.Add(later)
		if later > BudgetWindow {
			g.Starts = nil
			g.IdeaStarts = f.Starts
			g.IdeaStartsFrom = f.Ideas[0].At
		}
		if got := Decide(g); len(got.Starts) != 0 {
			t.Errorf("%v later: starts = %+v", later, got.Starts)
		}
		// The label taken off and added again while the start is known:
		// still none.
		h := g
		h.Ideas = []PlannerQuestion{{Ref: "#40", At: g.Now.Add(-time.Minute)}}
		if later > BudgetWindow {
			h.IdeaStartsFrom = f.Now
		}
		if got := Decide(h); len(got.Starts) != 0 {
			t.Errorf("%v later, labelled again: starts = %+v", later, got.Starts)
		}
		g.Ideas = append(slices.Clip(g.Ideas), PlannerQuestion{Ref: "#41", At: g.Now.Add(-time.Minute)})
		if got := Decide(g); len(got.Starts) != 1 || got.Starts[0].Task != "#41" {
			t.Errorf("%v later with #41 opened: starts = %+v", later, got.Starts)
		}
	}
}
