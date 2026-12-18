package settings

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
)

// planner and planner_daily put over the server's: empty and 0 keep the
// server's, a saved value Mergepace can't read counts as off or as the
// default number (never higher), and new values outside the choices are
// refused.
func TestPlannerSettings(t *testing.T) {
	t.Parallel()
	base := config.Default()
	base.Planner, base.PlannerDaily = config.PlannerQuestions, 10
	at := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)
	st := good("acme/app", at)
	if c := st.Apply(base); c.PlannerLevel() != config.PlannerQuestions || c.PlannerDailyStarts() != 10 {
		t.Fatalf("unset: %q, %d, want the server's", c.PlannerLevel(), c.PlannerDailyStarts())
	}
	st.Planner, st.PlannerDaily = " ALL ", 3
	st = st.Clean()
	if err := st.Validate(); err != nil {
		t.Fatal(err)
	}
	if c := st.Apply(base); c.PlannerLevel() != config.PlannerAll || c.PlannerDailyStarts() != 3 {
		t.Fatalf("saved: %q, %d", c.PlannerLevel(), c.PlannerDailyStarts())
	}
	// Saved values Mergepace can't read (an older or a damaged row).
	st.Planner, st.PlannerDaily = "everything", 99
	if c := st.Apply(base); c.PlannerLevel() != config.PlannerOff || c.PlannerDailyStarts() != min(config.DefaultPlannerDaily, base.PlannerDaily) {
		t.Fatalf("unreadable: %q, %d, want off and the default, never above the server's", c.PlannerLevel(), c.PlannerDailyStarts())
	}
	for name, edit := range map[string]func(*Settings){
		"planner":     func(st *Settings) { st.Planner = "everything" },
		"daily low":   func(st *Settings) { st.PlannerDaily = -1 },
		"daily high":  func(st *Settings) { st.PlannerDaily = config.MaxPlannerDaily + 1 },
		"planner off": nil,
	} {
		st := good("acme/app", at)
		if edit == nil {
			st.Planner, st.PlannerDaily = config.PlannerOff, config.MaxPlannerDaily
			if err := st.Validate(); err != nil {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		edit(&st)
		if st.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// Raising the planner lists what agents may do at the new setting;
// lowering or keeping it, and values Mergepace can't read, never do.
func TestPlannerLooser(t *testing.T) {
	t.Parallel()
	at := func(v string) config.Config {
		c := config.Default()
		c.Planner = v
		return c
	}
	for _, tc := range []struct {
		was, now string
		want     []string
	}{
		{"off", "questions", []string{plannerAnswers}},
		{"off", "questions_and_plans", []string{plannerAnswers, plannerTasks}},
		{"questions", "all", []string{plannerAnswers, plannerTasks}},
		{"questions_and_plans", "all", []string{plannerAnswers, plannerTasks}},
		{"nonsense", "questions", []string{plannerAnswers}},
		{"all", "off", nil},
		{"questions", "questions", nil},
		{"questions", "nonsense", nil},
		{"all", "questions", nil},
	} {
		if got := PlannerLooser(at(tc.was), at(tc.now)); !slices.Equal(got, tc.want) {
			t.Errorf("%s to %s: %q, want %q", tc.was, tc.now, got, tc.want)
		}
	}
	for _, l := range PlannerLooser(at("off"), at("all")) {
		if !strings.HasPrefix(l, "Looser: ") {
			t.Errorf("%q doesn't start with Looser:", l)
		}
	}
}

// A saved row with a planner value Mergepace can't read (a newer copy's, or
// a damaged row) is kept: the planner counts as off, never as the server's,
// and the row's other settings stay in force.
func TestPlannerUnreadableSaved(t *testing.T) {
	t.Parallel()
	base := config.Default()
	base.Planner, base.PlannerDaily = config.PlannerAll, 10
	at := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)
	for name, edit := range map[string]func(*Settings){
		"planner":    func(st *Settings) { st.Planner = "everything" },
		"daily high": func(st *Settings) { st.Planner, st.PlannerDaily = config.PlannerOff, config.MaxPlannerDaily+1 },
	} {
		row := good("acme/app", at)
		row.Label = "own-label"
		edit(&row)
		for how, load := range map[string]func(*Store) bool{
			"restore": func(s *Store) bool { n, _ := s.Restore([]Settings{row}); return n == 1 },
			"adopt":   func(s *Store) bool { return s.Adopt("acme/app", row, true) },
		} {
			s := &Store{Base: base}
			if !load(s) {
				t.Errorf("%s, %s: the row was dropped", name, how)
				continue
			}
			c := s.Config("acme/app")
			if c.PlannerLevel() != config.PlannerOff || c.PlannerDailyStarts() > base.PlannerDaily {
				t.Errorf("%s, %s: planner %q, %d starts, want off", name, how, c.PlannerLevel(), c.PlannerDailyStarts())
			}
			if c.Tasks.Label != "own-label" {
				t.Errorf("%s, %s: label %q, want the row's kept", name, how, c.Tasks.Label)
			}
		}
		// New input with the same value is still refused.
		if row.Validate() == nil {
			t.Errorf("%s: accepted as new input", name)
		}
	}
}

// The plan label is put over the server's as the question label is: empty
// keeps the server's, a saved value Mergepace can't read counts as plan
// (and the row is kept), and new values that clash with the other labels
// are refused. Follow-up tasks are the repository's own once it saved
// settings, the server's before (From), and a saved value Mergepace can't
// read counts as false.
func TestPlanLabelAndFollowUpTasks(t *testing.T) {
	t.Parallel()
	base := config.Default()
	base.Tasks.PlanLabel, base.PlannerFollowUpTasks = "server-plan", true
	at := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)
	st := good("acme/app", at)
	if c := st.Apply(base); c.Tasks.PlanLabel != "server-plan" || c.PlannerFollowUpTasks {
		t.Fatalf("unset: %q, %v; want the server's label and the row's own false", c.Tasks.PlanLabel, c.PlannerFollowUpTasks)
	}
	if !bool(From("acme/app", base).PlannerFollowUpTasks) || From("acme/app", base).PlanLabel != "" {
		t.Fatalf("From: %+v, want the server's follow-up tasks and no plan label of its own", From("acme/app", base))
	}
	st.PlanLabel, st.PlannerFollowUpTasks = " to-plan ", true
	st = st.Clean()
	if err := st.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := st.ValidateWith(base); err != nil {
		t.Fatal(err)
	}
	if c := st.Apply(base); c.Tasks.PlanLabel != "to-plan" || !c.PlannerFollowUpTasks {
		t.Fatalf("saved: %q, %v", c.Tasks.PlanLabel, c.PlannerFollowUpTasks)
	}
	for name, edit := range map[string]func(*Settings){
		"too long":          func(st *Settings) { st.PlanLabel = strings.Repeat("p", MaxLabel+1) },
		"comma":             func(st *Settings) { st.PlanLabel = "a,b" },
		"control":           func(st *Settings) { st.PlanLabel = "pl\x01an" },
		"task label":        func(st *Settings) { st.PlanLabel = "READY" },
		"urgent label":      func(st *Settings) { st.UrgentLabel, st.PlanLabel = "now", "now" },
		"strong label":      func(st *Settings) { st.StrongLabel, st.PlanLabel = "big", "Big" },
		"light label":       func(st *Settings) { st.LightLabel, st.PlanLabel = "small", "small" },
		"question label":    func(st *Settings) { st.QuestionLabel, st.PlanLabel = "ask", "ask" },
		"question as plan":  func(st *Settings) { st.QuestionLabel, st.PlanLabel = "plan-it", "Plan-It" },
		"hidden on a label": func(st *Settings) { st.PlanLabel = "pl​an" },
	} {
		st := good("acme/app", at)
		edit(&st)
		if st.Validate() == nil && st.NewHidden(Settings{}) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// Clashes with the labels in force (the server's, for those left blank).
	for name, edit := range map[string]func(*Settings){
		"server's urgent":   func(st *Settings) { st.PlanLabel = base.Tasks.UrgentLabel },
		"server's question": func(st *Settings) { st.PlanLabel = base.Tasks.QuestionLabel },
		"question as the server's plan": func(st *Settings) {
			st.QuestionLabel = "server-plan"
		},
	} {
		st := good("acme/app", at)
		edit(&st)
		if err := st.ValidateWith(base); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// A saved plan label Mergepace can't read: the row is kept, the label
	// counts as plan.
	row := good("acme/app", at)
	row.PlanLabel = strings.Repeat("p", MaxLabel+1)
	if row.validSaved() != nil {
		t.Fatalf("saved row with a plan label it can't read dropped: %v", row.validSaved())
	}
	if c := row.Apply(base); c.Tasks.PlanLabel != config.DefaultPlanLabel {
		t.Fatalf("unreadable plan label counts as %q, want plan", c.Tasks.PlanLabel)
	}
	// A saved follow-up value Mergepace can't read counts as false, and
	// the row still loads.
	for raw, want := range map[string]bool{`true`: true, `false`: false, `"yes"`: false, `1`: false, `null`: false, `{"on":true}`: false} {
		var got Settings
		if err := json.Unmarshal([]byte(`{"repo":"acme/app","planner_follow_up_tasks":`+raw+`}`), &got); err != nil {
			t.Errorf("%s: %v", raw, err)
			continue
		}
		if bool(got.PlannerFollowUpTasks) != want {
			t.Errorf("%s reads as %v, want %v", raw, got.PlannerFollowUpTasks, want)
		}
	}
}

// PlanLabelProblem checks only the plan label: the rest of the row (here
// planner starts a day out of range, which a saved row keeps) never counts.
func TestPlanLabelProblem(t *testing.T) {
	t.Parallel()

	base := config.Default()
	prev := From("acme/app", base)
	prev.PlannerDaily = 99
	for name, tc := range map[string]struct {
		label, was, want string
	}{
		"server's":       {"", "", ""},
		"fine":           {"todo", "", ""},
		"padded":         {" todo ", "", ""},
		"too long":       {strings.Repeat("p", MaxLabel+1), "", "must be 1 to"},
		"comma":          {"a,b", "", "must be 1 to"},
		"control":        {"pl\x01an", "", "must be 1 to"},
		"hidden, new":    {"pl\u200ban", "", "invisible or control character"},
		"hidden, kept":   {"pl\u200ban", "pl\u200ban", ""},
		"task label":     {"Agent-Ready", "", "must differ from the task"},
		"question label": {base.Tasks.QuestionLabel, "", "question and plan labels must differ"},
	} {
		st := prev
		st.PlanLabel = tc.label
		was := prev
		was.PlanLabel = tc.was
		err := st.PlanLabelProblem(was, base)
		if (tc.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
	// The server's plan label clashing with this repository's question label.
	st := prev
	st.QuestionLabel = base.Tasks.PlanLabel
	if err := st.PlanLabelProblem(prev, base); err == nil || !strings.Contains(err.Error(), "question and plan labels must differ") {
		t.Errorf("server's plan label as the question label: %v", err)
	}
}

// Renaming the plan label is looser only while the planner turns
// plan-labelled issues into tasks before and after; turning follow-up
// tasks on is always looser, turning them off never.
func TestPlannerLooserPlanLabelAndFollowUps(t *testing.T) {
	t.Parallel()
	cfg := func(planner, label string, followUps bool) config.Config {
		c := config.Default()
		c.Planner, c.Tasks.PlanLabel, c.PlannerFollowUpTasks = planner, label, followUps
		return c
	}
	rename := `Looser: the plan label was "plan", now "todo"; issues with the "todo" label would start a planner agent.`
	for _, tc := range []struct {
		name     string
		was, now config.Config
		want     []string
	}{
		{"rename, plans", cfg("questions_and_plans", "plan", false), cfg("questions_and_plans", "todo", false), []string{rename}},
		{"rename, all", cfg("all", "plan", false), cfg("all", "todo", false), []string{rename}},
		{"rename, case only", cfg("all", "plan", false), cfg("all", "PLAN", false), nil},
		{"rename, questions", cfg("questions", "plan", false), cfg("questions", "todo", false), nil},
		{"rename, off", cfg("off", "plan", false), cfg("off", "todo", false), nil},
		{"rename and lower", cfg("all", "plan", false), cfg("questions", "todo", false), nil},
		{"rename and raise", cfg("questions", "plan", false), cfg("all", "todo", false), []string{plannerAnswers, plannerTasks}},
		{"follow-ups on", cfg("all", "plan", false), cfg("all", "plan", true), []string{plannerFollowUps}},
		{"follow-ups on, planner off", cfg("off", "plan", false), cfg("off", "plan", true), []string{plannerFollowUps}},
		{"follow-ups off", cfg("all", "plan", true), cfg("all", "plan", false), nil},
		{"follow-ups stay on", cfg("all", "plan", true), cfg("all", "plan", true), nil},
	} {
		if got := PlannerLooser(tc.was, tc.now); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	if plannerFollowUps != "Looser: follow-up issues from reviews go to builders without a person." {
		t.Errorf("follow-ups line %q", plannerFollowUps)
	}
}

// A clash with the plan label that the saved row already had in force
// (from before the plan label existed) is kept on a save that changes
// neither label; setting or changing either label into a clash is
// refused.
func TestValidateOverKeepsOldPlanClash(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		saved Settings
		edit  func(*Settings)
		want  string
	}{
		"task label plan, other change":     {Settings{Label: "plan"}, func(st *Settings) { st.ClaimMinutes = 90 }, ""},
		"question label plan, other change": {Settings{Label: "agent-ready", QuestionLabel: "plan"}, func(st *Settings) { st.ClaimMinutes = 90 }, ""},
		"task label case only":              {Settings{Label: "plan"}, func(st *Settings) { st.Label = "Plan" }, ""},
		"plan label moved away":             {Settings{Label: "plan"}, func(st *Settings) { st.PlanLabel = "todo" }, ""},
		"task label into a clash":           {Settings{Label: "agent-ready"}, func(st *Settings) { st.Label = "plan" }, "must differ from the task"},
		"another label into a clash":        {Settings{Label: "plan"}, func(st *Settings) { st.UrgentLabel = "PLAN" }, "must differ from the task"},
		"question label into a clash":       {Settings{Label: "agent-ready"}, func(st *Settings) { st.QuestionLabel = "plan" }, "question and plan labels must differ"},
		"plan label onto the task label":    {Settings{Label: "plan", PlanLabel: "todo"}, func(st *Settings) { st.PlanLabel = "" }, "must differ from the task"},
	} {
		s := &Store{Base: config.Default()}
		row := tc.saved
		row.Repo, row.MinAgents, row.MaxAgents, row.TargetMergeHours, row.ClaimMinutes = "acme/app", 1, 3, 2, 120
		if n, _ := s.Restore([]Settings{row}); n != 1 {
			t.Fatalf("%s: the saved row wasn't kept", name)
		}
		_, _, err := s.Update("acme/app", tc.edit)
		if (tc.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}

// QuestionLabelProblem checks only the question label, against the row
// as it will be saved (its own plan label), never the rest of the row.
func TestQuestionLabelProblem(t *testing.T) {
	t.Parallel()

	base := config.Default()
	prev := From("acme/app", base)
	prev.PlannerDaily = 99 // the rest of the row never counts
	for name, tc := range map[string]struct {
		question, plan, want string
	}{
		"server's":                 {"", "", ""},
		"fine":                     {"on-hold", "", ""},
		"server's plan label":      {"plan", "", "question and plan labels must differ"},
		"own plan label elsewhere": {"plan", "todo", ""},
		"own plan label":           {"todo", "todo", "question and plan labels must differ"},
		"task label":               {"agent-ready", "", "must differ from the task"},
		"comma":                    {"a,b", "", "must be 1 to"},
		"hidden":                   {"on​hold", "", "invisible or control character"},
	} {
		st := prev
		st.QuestionLabel, st.PlanLabel = tc.question, tc.plan
		err := st.QuestionLabelProblem(prev, base)
		if (tc.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}

// The planner skip limit puts over the server's: nil keeps it, 0 turns the
// rule off, a saved number Mergepace can't read counts as the default, and a
// new one outside 0 to 50 is refused.
func TestPlannerSkipLimitSetting(t *testing.T) {
	t.Parallel()
	base := config.Default()
	base.PlannerSkipLimit = 9
	at := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	st := good("acme/app", at)
	if c := st.Apply(base); c.PlannerSkipLimitValue() != 9 {
		t.Fatalf("unset: %d, want the server's 9", c.PlannerSkipLimitValue())
	}
	for _, n := range []int{0, 3, config.MaxPlannerSkipLimit} {
		st.PlannerSkipLimit = &n
		if err := st.Validate(); err != nil {
			t.Errorf("%d: %v", n, err)
		}
		if c := st.Apply(base); c.PlannerSkipLimitValue() != n {
			t.Errorf("saved %d gives %d", n, c.PlannerSkipLimitValue())
		}
	}
	for _, n := range []int{-1, config.MaxPlannerSkipLimit + 1} {
		st.PlannerSkipLimit = &n
		if err := st.Validate(); err == nil {
			t.Errorf("%d: Validate took it", n)
		}
		if c := st.Apply(base); c.PlannerSkipLimitValue() != config.DefaultPlannerSkipLimit {
			t.Errorf("unreadable %d gives %d, want the default", n, c.PlannerSkipLimitValue())
		}
	}
}
