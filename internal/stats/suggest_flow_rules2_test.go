package stats

import (
	"reflect"
	"strings"
	"testing"
)

func mech(n int, title, folder string) []FlowTask {
	var out []FlowTask
	for i := 0; i < n; i++ {
		out = append(out, FlowTask{
			Ref: "#" + string(rune('A'+i)), Title: title,
			Paths:     []string{folder + "/f" + string(rune('a'+i)) + ".go", folder + "/f" + string(rune('a'+i)) + "_test.go"},
			AgentRuns: 1, TestRuns: 3,
		})
	}
	return out
}

// Rule 26: the threshold, the folder, the kinds and the one action.
func TestOneFileTasks(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		tasks []FlowTask
		shown bool
		has   []string
	}{
		{"5 splits", mech(5, "Split web/server.go: part 2", "internal/web"), true,
			[]string{"5 tasks are file splits in internal/web", "about 3 test runs", "Do them as one task"}},
		{"4 splits", mech(4, "Split a file", "internal/web"), false, nil},
		{"renames", mech(6, "Rename the old helper", "internal/web"), true, []string{"6 tasks are renames in internal/web"}},
		{"moves", mech(5, "Move the file", "internal/web"), true, []string{"file moves"}},
		{"not mechanical", mech(9, "Add a feature", "internal/web"), false, nil},
		{"word inside another word", mech(9, "Splitter and removed", "internal/web"), false, nil},
		{"mixed kinds don't add up", append(mech(3, "Split a", "internal/web"), mech(3, "Rename b", "internal/web")...), false, nil},
		{"mixed folders don't add up", append(mech(3, "Split a", "internal/web"), mech(3, "Split b", "internal/stats")...), false, nil},
		{"no paths", []FlowTask{{Title: "Split", Ref: "#1"}, {Title: "Split", Ref: "#2"}, {Title: "Split", Ref: "#3"}, {Title: "Split", Ref: "#4"}, {Title: "Split", Ref: "#5"}}, false, nil},
	}
	for _, c := range cases {
		s, ok := findSuggestion(Suggest(SuggestInput{OpenTasks: c.tasks}), SuggestOneFileTasks)
		if ok != c.shown {
			t.Errorf("%s: shown = %v, want %v", c.name, ok, c.shown)
			continue
		}
		if !ok {
			continue
		}
		for _, h := range c.has {
			if !strings.Contains(s.Sentence, h) {
				t.Errorf("%s: sentence %q lacks %q", c.name, s.Sentence, h)
			}
		}
		if s.Kind != KindAsk || s.Action() != ActionMakeTask || s.NewTask == nil || s.Why == "" || len(s.Numbers) == 0 {
			t.Errorf("%s: %+v", c.name, s)
		}
	}
}

// The new task joins every Path once and lists the old tasks to close;
// the suggestion itself saves nothing.
func TestOneFileTasksNewTask(t *testing.T) {
	t.Parallel()
	tasks := mech(5, "Split file", "internal/web")
	tasks[1].Paths = append(tasks[1].Paths, tasks[0].Paths[0]) // a shared Path
	s, ok := oneFileTasks(SuggestInput{OpenTasks: tasks})
	if !ok {
		t.Fatal("not shown")
	}
	if len(s.NewTask.Paths) != 10 {
		t.Errorf("paths = %v", s.NewTask.Paths)
	}
	if want := []string{"#A", "#B", "#C", "#D", "#E"}; !reflect.DeepEqual(s.NewTask.Close, want) {
		t.Errorf("close = %v, want %v", s.NewTask.Close, want)
	}
}

func TestTaskFolder(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"internal/web/a.go,internal/web/a_test.go": "internal/web",
		"internal/web/**":                          "internal/web",
		"internal/web/a.go,internal/stats/b.go":    "internal",
		"a.go":                                     "",
		"a.go,internal/x.go":                       "",
		"":                                         "",
	} {
		var paths []string
		if in != "" {
			paths = strings.Split(in, ",")
		}
		if got := taskFolder(paths); got != want {
			t.Errorf("taskFolder(%q) = %q, want %q", in, got, want)
		}
	}
}

// Rule 27: the threshold, the top start reason and done versus ask.
func TestEmptyStartsRule(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		in    EmptyByReason
		shown bool
		kind  Kind
		has   []string
	}{
		{"open limit, done", EmptyByReason{"new_work": {"open_limit": 242}}, true, KindDone,
			[]string{"242 builder starts today found no task", "while the open pull request limit was full", "Mergepace now holds those starts"}},
		{"at threshold", EmptyByReason{"new_work": {"open_limit": 20}}, true, KindDone, nil},
		{"19", EmptyByReason{"new_work": {"open_limit": 19}}, false, "", nil},
		{"other rule, ask", EmptyByReason{"merge": {"no_free_task": 90}, "new_work": {"open_limit": 10}}, true, KindAsk,
			[]string{"90 starts to merge a ready pull request found nothing to do: no free task fit the agent."}},
		{"new work, other reason, ask", EmptyByReason{"new_work": {"files_in_use": 30}}, true, KindAsk,
			[]string{"30 starts to take new work", "files were in use"}},
		{"no reason saved", EmptyByReason{"checks": {"": 25}}, true, KindAsk, []string{"no reason was saved"}},
		{"none", nil, false, "", nil},
	}
	for _, c := range cases {
		s, ok := findSuggestion(Suggest(SuggestInput{EmptyStarts: c.in}), SuggestEmptyStarts)
		if ok != c.shown {
			t.Errorf("%s: shown = %v, want %v", c.name, ok, c.shown)
			continue
		}
		if !ok {
			continue
		}
		for _, h := range c.has {
			if !strings.Contains(s.Sentence, h) {
				t.Errorf("%s: sentence %q lacks %q", c.name, s.Sentence, h)
			}
		}
		wantAction := ActionOpen
		if c.kind == KindDone {
			wantAction = ActionNone
		}
		if s.Kind != c.kind || s.Action() != wantAction || s.Why == "" || len(s.Numbers) == 0 {
			t.Errorf("%s: kind %q action %q", c.name, s.Kind, s.Action())
		}
	}
}

// Rule 27 has no time, so it sorts by count after the timed rules.
func TestEmptyStartsOrder(t *testing.T) {
	t.Parallel()
	in := flowWith(func(f *FlowInput) {
		f.Merges, f.MergesWithMainRun, f.MainRuns, f.MainMachine = 10, 10, 10, 5*60*1e9
	})
	in.EmptyStarts = EmptyByReason{"merge": {"no_free_task": 50}}
	in.OpenTasks = mech(5, "Split x", "internal/web")
	var ids []string
	for _, s := range Suggest(in) {
		ids = append(ids, s.ID)
	}
	if want := []string{SuggestMainPerMerge, SuggestEmptyStarts, SuggestOneFileTasks}; !reflect.DeepEqual(ids, want) {
		t.Errorf("order = %v, want %v", ids, want)
	}
}
