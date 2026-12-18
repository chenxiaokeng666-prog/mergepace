package route

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/github"
)

// #4631: the queue the dispatcher counts free tasks from and next_task
// decide with one check (holdOf), so nothing is started for a task that
// can't be handed out. Every free task here waits for files of an open pull
// request or for another task.
func TestQueueAndNextAgreeWhenEveryTaskIsHeld(t *testing.T) {
	t.Parallel()
	f := baseFake()
	f.open = append(f.open, github.PullRequest{Number: 9})
	f.files[9] = []string{"web/a.go"}
	f.issues = []github.Issue{
		{Number: 20, Title: "a", Body: "Paths: web/a.go"},
		{Number: 21, Title: "b", Body: "Paths: web/b.go\nAfter: #20"},
	}
	r := newRouter(t, f)
	ctx := context.Background()
	q, err := r.Queue(ctx, "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if q.Ready != 0 || q.FreeTier != "" {
		t.Fatalf("ready %d, free tier %q; want none free", q.Ready, q.FreeTier)
	}
	for _, want := range []string{"Nothing to start:", "files of PR #9", "(After:)"} {
		if !strings.Contains(q.NothingStartable, want) {
			t.Fatalf("held line %q lacks %q", q.NothingStartable, want)
		}
	}
	res, err := r.Next(ctx, "acme/app", "octo/builder-1")
	if err != nil {
		t.Fatal(err)
	}
	if res.Status == Assigned {
		t.Fatalf("next_task handed out %+v although the queue counted none free", res.Task)
	}
}

// A free task is counted and next_task hands it out; no held line.
func TestQueueFreeTaskHasNoHeldLine(t *testing.T) {
	t.Parallel()
	f := baseFake()
	f.issues = []github.Issue{{Number: 20, Title: "a", Body: "Paths: web/a.go"}}
	q, err := newRouter(t, f).Queue(context.Background(), "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if q.Ready != 1 || q.NothingStartable != "" {
		t.Fatalf("ready %d, line %q; want 1 and none", q.Ready, q.NothingStartable)
	}
}

func TestNothingStartableWords(t *testing.T) {
	t.Parallel()
	got := nothingStartable(map[string]*heldTally{
		"an Allow":          {n: 4, first: "#7"},
		"files of PR #4596": {n: 5, first: "#8", folds: true},
		"x":                 {n: 1, first: "#9"},
	})
	want := "Nothing to start: 5 tasks wait for files of PR #4596, 4 for an Allow (#7), 1 for x (#9)"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if nothingStartable(nil) != "" {
		t.Fatal("no held tasks must give no line")
	}
	if got := nothingStartable(map[string]*heldTally{"a": {n: 1, first: "#1"}}); got != "Nothing to start: 1 task waits for a (#1)" {
		t.Fatalf("got %q", got)
	}
}

// #5140: past the named waits, only files and After: are folded; every
// reason a person can act on is named with its first task.
func TestNothingStartableNamesEveryActionableReason(t *testing.T) {
	t.Parallel()
	by := map[string]*heldTally{
		"the tasks they come after (After:)": {n: 11, first: "#1", folds: true},
		"files of PR #1":                     {n: 5, first: "#2", folds: true},
		"files of PR #2":                     {n: 4, first: "#3", folds: true},
		"files of PR #3":                     {n: 3, first: "#4", folds: true},
		"files of PR #4":                     {n: 2, first: "#5", folds: true},
		"an Allow":                           {n: 1, first: "#5003"},
		"a stronger agent":                   {n: 1, first: "#5091"},
		"a claim just given back":            {n: 1, first: "#4919"},
	}
	got := nothingStartable(by)
	for _, want := range []string{"an Allow (#5003)", "a stronger agent (#5091)", "a claim just given back (#4919)", "2 more for files or the tasks they come after (After:)"} {
		if !strings.Contains(got, want) {
			t.Fatalf("line %q lacks %q", got, want)
		}
	}
	if strings.Contains(got, "other reasons") {
		t.Fatalf("line %q hides reasons", got)
	}
}

// A claim given back whose grace ended after the queue's snapshot was read
// makes Queue neither fail nor count the task free: it stays held, the
// strict answer, and next_task agrees once it reads again.
func TestQueueAfterReleaseGraceEndedIsNotAnError(t *testing.T) {
	t.Parallel()
	f := releaseFake()
	r := newRouter(t, f)
	clock := now
	r.Now = func() time.Time { return clock }
	r.CacheFor = 10 * time.Minute // the snapshot stays from before the grace ended
	ctx := context.Background()
	res, err := r.Next(ctx, "acme/app", "builder-1")
	if err != nil || res.Task == nil || res.Task.Ref != "#12" {
		t.Fatalf("first: %+v, %v", res, err)
	}
	if err := r.Leases.Release(res.Lease.ID); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(releaseGrace + time.Second)
	q, err := r.Queue(ctx, "acme/app")
	if err != nil {
		t.Fatalf("queue after the grace ended: %v", err)
	}
	if q.Ready != 0 || !strings.Contains(q.NothingStartable, "a claim just given back") {
		t.Fatalf("ready %d, line %q; want the task held as just given back", q.Ready, q.NothingStartable)
	}
	next, err := r.Next(ctx, "acme/app", "builder-2")
	if err != nil || next.Task == nil || next.Task.Ref != "#12" {
		t.Fatalf("next_task after the grace: %+v, %v; want #12 once it reads again", next, err)
	}
}

// A task set aside for its claims given back is named with its task, in
// plain words (#5114, #5300).
func TestNothingStartableGivenBack(t *testing.T) {
	t.Parallel()
	by := map[string]*heldTally{}
	h := hold{class: heldAside, skip: Skip{Task: "#5140", Kind: SkipGivenBack}}
	addHeld(by, heldPhrase(h), "#5140", false)
	if got, want := nothingStartable(by), "Nothing to start: 1 task waits for a person: builders gave it back twice (#5140)"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got := heldPhrase(hold{class: heldAside, skip: Skip{Kind: SkipReviewRounds}}); got != "a person (set aside)" {
		t.Fatalf("review rounds: %q", got)
	}
}
