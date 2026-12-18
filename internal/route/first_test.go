package route

import (
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/github"
)

// firstFake has three tasks without Paths, oldest first.
func firstFake() *fake {
	f := baseFake()
	f.open, f.files = nil, nil
	f.issues = []github.Issue{
		{Number: 1, Title: "One", Body: "no paths", Labels: []github.Label{{Name: "agent-ready"}}},
		{Number: 2, Title: "Two", Body: "no paths", Labels: []github.Label{{Name: "agent-ready"}, {Name: "security"}}},
		{Number: 3, Title: "Three", Body: "no paths", Labels: []github.Label{{Name: "agent-ready"}}},
	}
	return f
}

func firstNext(t *testing.T, r *Router) string {
	t.Helper()
	ref, res := nextRef(t, r, "builder-1")
	if ref == "" {
		t.Fatalf("got %+v, want a task", res)
	}
	return ref
}

// A task listed in routing.first goes before the rest, in list order; a
// focus label still goes before it; once it ends, the order is the usual.
func TestFirstOrder(t *testing.T) {
	t.Parallel()
	until := now.Add(48 * time.Hour)
	r := newRouter(t, firstFake())
	r.Config.Routing.First = []config.FirstTask{{Ref: "#3", Until: until}}
	if got := firstNext(t, r); got != "#3" {
		t.Errorf("first: got %s, want #3", got)
	}
	r = newRouter(t, firstFake())
	r.Config.Routing.First = []config.FirstTask{{Ref: "#3", Until: until}}
	r.Config.Tasks.Focus = []string{"security"}
	if got := firstNext(t, r); got != "#2" {
		t.Errorf("focus label: got %s, want #2", got)
	}
	r = newRouter(t, firstFake())
	r.Config.Routing.First = []config.FirstTask{{Ref: "#3", Until: now.Add(-time.Minute)}}
	if got := firstNext(t, r); got != "#1" {
		t.Errorf("ended: got %s, want #1", got)
	}
	// More than a week ahead can't have been saved by Mergepace: ignored.
	r = newRouter(t, firstFake())
	r.Config.Routing.First = []config.FirstTask{{Ref: "#3", Until: now.Add(8 * 24 * time.Hour)}}
	if got := firstNext(t, r); got != "#1" {
		t.Errorf("too far ahead: got %s, want #1", got)
	}
}

// The listed task ends when it ends, even with the list cached: the list
// of tasks is read again when the active refs change.
func TestFirstExpiresWhileRunning(t *testing.T) {
	t.Parallel()
	at := now
	r := newRouter(t, firstFake())
	r.Now = func() time.Time { return at }
	r.Config.Routing.First = []config.FirstTask{{Ref: "#3", Until: now.Add(time.Hour)}}
	if got := firstNext(t, r); got != "#3" {
		t.Fatalf("got %s, want #3", got)
	}
	if _, err := r.Leases.ReleaseTask("acme/app", "#3"); err != nil {
		t.Fatal(err)
	}
	at = now.Add(2 * time.Hour)
	if got := firstNext(t, r); got != "#1" {
		t.Errorf("after the end: got %s, want #1", got)
	}
}

// A task held for another reason isn't handed out because it is listed.
func TestFirstDoesNotUnhold(t *testing.T) {
	t.Parallel()
	f := firstFake()
	f.issues[2].Body = "Paths: internal/web/settings.go"
	f.open = []github.PullRequest{samePull(7, "claude/5-api", "claude[bot]")}
	f.files = map[int][]string{7: {"internal/web/api.go"}}
	r := newRouter(t, f)
	r.Config.Routing.OneAtATime = []string{"internal/web/*.go"}
	r.Config.Routing.First = []config.FirstTask{{Ref: "#3", Until: now.Add(time.Hour)}}
	if got := firstNext(t, r); got != "#1" {
		t.Errorf("got %s, want #1 (#3 is held)", got)
	}
}

func TestMergeTasksFirstOrder(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	mk := func(ref string, age, prio int, labels ...string) Task {
		return Task{Ref: ref, Number: issueNumber(ref), Order: t0.Add(time.Duration(age) * time.Hour), Priority: prio, SourceName: "github", labels: labels}
	}
	tasks := []Task{mk("#1", 0, 0), mk("#2", 1, 0), mk("#3", 2, 0, "docs"), mk("#4", 3, 3), mk("#5", 4, 0), mk("#6", 5, 0)}
	got := refsOf(mergeTasks(tasks, []string{"docs"}, []string{"#6", "#2"}))
	want := []string{"#4", "#3", "#6", "#2", "#1", "#5"}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order = %v, want %v", got, want)
		}
	}
}
