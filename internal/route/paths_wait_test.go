package route

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/github"
)

func pathsWaitRouter(t *testing.T, issues []github.Issue, can func() bool) (*Router, *time.Time) {
	t.Helper()
	f := baseFake()
	f.open, f.files = nil, nil
	f.issues = issues
	r := newRouter(t, f)
	clock := now
	r.Now = func() time.Time { return clock }
	if can != nil {
		r.PlannerCanStart = func(context.Context, string) bool { return can() }
	}
	return r, &clock
}

func noPathsIssue(age time.Duration) []github.Issue {
	return []github.Issue{{Number: 12, Title: "Docs", Body: "no paths here", CreatedAt: now.Add(-age)}}
}

// With a planner possible, a task with no Paths isn't handed out and the
// queue says the files are being worked out.
func TestNoPathsTaskWaitsForPlanner(t *testing.T) {
	t.Parallel()
	r, _ := pathsWaitRouter(t, noPathsIssue(5*time.Minute), func() bool { return true })
	res, err := r.Next(context.Background(), "acme/app", "builder-1")
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Wait || res.Task != nil || len(res.Skipped) != 1 || res.Skipped[0].With != "Working out files for #12…" {
		t.Fatalf("got %s %q %+v", res.Status, res.Reason, res.Skipped)
	}
	if q := queued(t, r, "#12"); q.WaitsFor != "Working out files for #12…" {
		t.Fatalf("waits for %q", q.WaitsFor)
	}
}

// After 60 minutes, or with no planner possible, it goes out as today.
func TestNoPathsTaskGoesOutWhenWaitEnds(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		can  func() bool
		age  time.Duration
		step time.Duration
	}{
		{"nil planner", nil, 5 * time.Minute, 0},
		{"planner can't start", func() bool { return false }, 5 * time.Minute, 0},
		{"an hour passed", func() bool { return true }, 5 * time.Minute, 55 * time.Minute},
		{"written long ago", func() bool { return true }, 3 * time.Hour, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r, clock := pathsWaitRouter(t, noPathsIssue(tc.age), tc.can)
			*clock = clock.Add(tc.step)
			res, err := r.Next(context.Background(), "acme/app", "builder-1")
			if err != nil {
				t.Fatal(err)
			}
			if res.Status != Assigned || res.Task == nil || res.Task.Ref != "#12" || !strings.HasPrefix(res.Reason, noPathsLine) {
				t.Fatalf("got %s %q", res.Status, res.Reason)
			}
		})
	}
}

// Just before the hour is up it still waits.
func TestNoPathsTaskStillWaitsJustBeforeAnHour(t *testing.T) {
	t.Parallel()
	r, clock := pathsWaitRouter(t, noPathsIssue(0), func() bool { return true })
	*clock = clock.Add(pathsWaitFor - time.Second)
	res, _ := r.Next(context.Background(), "acme/app", "builder-1")
	if res.Status != Wait {
		t.Fatalf("got %s %q", res.Status, res.Reason)
	}
}

// Paths a person typed are used as given: the task is never held.
func TestTaskWithPathsIsNeverHeldForPlanner(t *testing.T) {
	t.Parallel()
	issues := []github.Issue{{Number: 13, Title: "API", Body: "Paths: api/x.go", CreatedAt: now}}
	r, _ := pathsWaitRouter(t, issues, func() bool { return true })
	res, _ := r.Next(context.Background(), "acme/app", "builder-1")
	if res.Status != Assigned || res.Task == nil || res.Task.Ref != "#13" {
		t.Fatalf("got %s %q", res.Status, res.Reason)
	}
}

// Another task goes out while the one with no Paths waits.
func TestWaitingTaskLetsOthersGoFirst(t *testing.T) {
	t.Parallel()
	issues := append(noPathsIssue(time.Minute), github.Issue{Number: 13, Title: "API", Body: "Paths: api/x.go", CreatedAt: now})
	r, _ := pathsWaitRouter(t, issues, func() bool { return true })
	res, _ := r.Next(context.Background(), "acme/app", "builder-1")
	if res.Status != Assigned || res.Task == nil || res.Task.Ref != "#13" {
		t.Fatalf("got %s %q", res.Status, res.Reason)
	}
}
