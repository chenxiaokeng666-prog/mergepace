package route

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/github"
)

// urgentFake has three free tasks, oldest first (#1, #2, #3), and #4 on the
// files of open PR #7.
func urgentFake() *fake {
	t0 := now.Add(-48 * time.Hour)
	return &fake{
		issues: []github.Issue{
			{Number: 1, Title: "Oldest", Body: "Paths: a/**", CreatedAt: t0},
			{Number: 2, Title: "Middle", Body: "Paths: b/**", CreatedAt: t0.Add(time.Hour)},
			{Number: 3, Title: "Newest", Body: "Paths: c/**", CreatedAt: t0.Add(2 * time.Hour)},
			{Number: 4, Title: "Clashes", Body: "Paths: api/openapi.yaml", CreatedAt: t0.Add(3 * time.Hour)},
		},
		open:   []github.PullRequest{{Number: 7}},
		files:  map[int][]string{7: {"api/openapi.yaml"}},
		recent: []github.PullRequest{merged(1), merged(1.5), merged(2)},
	}
}

func nextRef(t *testing.T, r *Router, agent string) (string, Result) {
	t.Helper()
	res, err := r.Next(context.Background(), "acme/app", agent)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Assigned || res.Task == nil {
		return "", res
	}
	return res.Task.Ref, res
}

func TestUrgentGoesBeforeOlderTasks(t *testing.T) {
	f := urgentFake()
	f.urgent = []int{3, 2}
	r := newRouter(t, f)
	var got []string
	for _, a := range []string{"a", "b", "c"} {
		ref, res := nextRef(t, r, a)
		if ref == "" {
			t.Fatalf("agent %s got %s: %s", a, res.Status, res.Reason)
		}
		got = append(got, ref)
	}
	// Urgent first, oldest first among them; then the rest as before.
	if want := []string{"#2", "#3", "#1"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("handed out %v, want %v", got, want)
	}
}

func TestUrgentButClashingIsSkipped(t *testing.T) {
	f := urgentFake()
	f.urgent = []int{4}
	r := newRouter(t, f)
	ref, res := nextRef(t, r, "a")
	if ref != "#1" {
		t.Fatalf("got %q (%s), want #1: urgent #4 clashes with PR #7", ref, res.Reason)
	}
	if len(res.Skipped) != 1 || res.Skipped[0].Task != "#4" || res.Skipped[0].With != "PR #7" {
		t.Fatalf("skipped = %+v, want #4 with PR #7", res.Skipped)
	}

	// Up next lists it first, tagged urgent, waiting for the pull request.
	q, err := r.Queue(context.Background(), "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if len(q.Tasks) == 0 || q.Tasks[0].Ref != "#4" || !q.Tasks[0].Urgent() || q.Tasks[0].WaitsFor != "PR #7" {
		t.Fatalf("queue = %+v, want urgent #4 first, waiting for PR #7", q.Tasks)
	}
	for _, qt := range q.Tasks[1:] {
		if qt.Urgent() {
			t.Errorf("%s is tagged urgent", qt.Ref)
		}
	}
}

func TestNoUrgentTasksKeepsOldestFirst(t *testing.T) {
	f := urgentFake()
	r := newRouter(t, f)
	var got []string
	for _, a := range []string{"a", "b", "c"} {
		ref, _ := nextRef(t, r, a)
		got = append(got, ref)
	}
	if want := []string{"#1", "#2", "#3"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("handed out %v, want %v", got, want)
	}
	q, err := r.Queue(context.Background(), "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	for _, qt := range q.Tasks {
		if qt.Urgent() || qt.Priority != 0 {
			t.Errorf("%s has priority %d", qt.Ref, qt.Priority)
		}
	}
}

// An issue with only the urgent label isn't a task.
func TestUrgentLabelAloneIsNotATask(t *testing.T) {
	f := urgentFake()
	f.issues = f.issues[:1]
	f.urgent = []int{99}
	g := GitHubIssues{Src: &urgentOnly{fake: f, extra: github.Issue{Number: 99}},
		Label: func(string) string { return "agent-ready" }, Urgent: func(string) string { return "agent-urgent" }}
	tasks, err := g.Tasks(context.Background(), "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 || tasks[0].Ref != "#1" || tasks[0].Urgent() {
		t.Fatalf("tasks = %+v, want only #1, not urgent", tasks)
	}
}

// urgentOnly adds one issue that carries only the urgent label.
type urgentOnly struct {
	*fake
	extra github.Issue
}

func (u *urgentOnly) OpenIssues(ctx context.Context, owner, name, label string) ([]github.Issue, error) {
	out, err := u.fake.OpenIssues(ctx, owner, name, label)
	if label == "agent-urgent" {
		out = append(out, u.extra)
	}
	return out, err
}

func TestGitHubIssuesUrgentLabel(t *testing.T) {
	ctx := context.Background()
	f := urgentFake()
	f.urgent = []int{2}
	label := func(string) string { return "agent-ready" }

	// Marked: priority 3.
	g := GitHubIssues{Src: f, Label: label, Urgent: func(string) string { return "agent-urgent" }}
	tasks, err := g.Tasks(ctx, "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range tasks {
		if want := map[bool]int{true: UrgentPriority}[tk.Ref == "#2"]; tk.Priority != want {
			t.Errorf("%s priority = %d, want %d", tk.Ref, tk.Priority, want)
		}
	}

	// No urgent label, or the same as the task label: no second read.
	for _, u := range []string{"", "  ", "Agent-Ready"} {
		f.urgentReads = 0
		g.Urgent = func(string) string { return u }
		tasks, err := g.Tasks(ctx, "acme/app")
		if err != nil || f.urgentReads != 0 {
			t.Fatalf("urgent label %q: err %v, %d urgent reads", u, err, f.urgentReads)
		}
		for _, tk := range tasks {
			if tk.Priority != 0 {
				t.Errorf("urgent label %q: %s has priority %d", u, tk.Ref, tk.Priority)
			}
		}
	}
	g.Urgent = nil
	if _, err := g.Tasks(ctx, "acme/app"); err != nil || f.urgentReads != 0 {
		t.Fatalf("no Urgent func: err %v, %d urgent reads", err, f.urgentReads)
	}

	// No tasks: the urgent label isn't read either.
	g.Urgent = func(string) string { return "agent-urgent" }
	empty := &fake{}
	if _, err := (GitHubIssues{Src: empty, Label: label, Urgent: g.Urgent}).Tasks(ctx, "acme/app"); err != nil || empty.urgentReads != 0 {
		t.Fatalf("no tasks: err %v, %d urgent reads", err, empty.urgentReads)
	}

	// A failed urgent read fails the list, rather than handing out in the
	// wrong order.
	f.urgentErr = errors.New("host down")
	if _, err := g.Tasks(ctx, "acme/app"); err == nil {
		t.Fatal("a failed urgent read was ignored")
	}
}

// A task from another source is urgent through its priority; nothing
// GitHub-specific is involved.
func TestUrgentFromAnotherSource(t *testing.T) {
	r := newRouter(t, urgentFake())
	t0 := now.Add(-time.Hour)
	r.TaskSources = []TaskSource{listSource{name: "builtin", tasks: []Task{
		{Ref: "LIN-1", Order: t0, Paths: []string{"x/**"}},
		{Ref: "LIN-2", Order: t0.Add(time.Minute), Paths: []string{"y/**"}, Priority: UrgentPriority},
		{Ref: "LIN-3", Order: t0.Add(-time.Minute), Paths: []string{"api/openapi.yaml"}, Priority: UrgentPriority},
	}}}
	ref, res := nextRef(t, r, "a")
	if ref != "LIN-2" {
		t.Fatalf("got %q, want LIN-2 (urgent; LIN-3 is urgent but clashes)", ref)
	}
	if len(res.Skipped) != 1 || res.Skipped[0].Task != "LIN-3" {
		t.Fatalf("skipped = %+v", res.Skipped)
	}
	if ref, _ := nextRef(t, r, "b"); ref != "LIN-1" {
		t.Fatalf("second agent got %q, want LIN-1", ref)
	}
}

// Changing the urgent label in a repository's settings reads the list again
// at once, rather than keeping the old order for up to a minute.
func TestUrgentLabelChangeReadsAgain(t *testing.T) {
	f := urgentFake()
	f.urgent = []int{3}
	f.labelled = map[string][]int{"something-else": nil}
	r := newRouter(t, f)
	cfg := config.Default()
	cfg.Tasks.UrgentLabel = "something-else" // no issue carries it
	r.ConfigFor = func(string) (config.Config, error) { return cfg, nil }
	first := func() Queued {
		t.Helper()
		q, err := r.Queue(context.Background(), "acme/app")
		if err != nil || len(q.Tasks) == 0 {
			t.Fatalf("queue = %+v, %v", q.Tasks, err)
		}
		return q.Tasks[0]
	}
	if got := first(); got.Ref != "#1" || got.Urgent() {
		t.Fatalf("first = %s (urgent %v), want #1, nothing urgent", got.Ref, got.Urgent())
	}
	cfg.Tasks.UrgentLabel = config.Default().Tasks.UrgentLabel
	if got := first(); got.Ref != "#3" || !got.Urgent() {
		t.Fatalf("first = %s (urgent %v) after the label changed, want urgent #3", got.Ref, got.Urgent())
	}
}
