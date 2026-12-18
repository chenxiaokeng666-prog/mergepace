package web

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/route"
	"github.com/mergepace/mergepace/internal/settings"
)

// askSource is a task source of "#N" issues that lists those carrying a
// label: asked, or err when set. It hands out no tasks.
type askSource struct {
	mu    *sync.Mutex
	asked *[]string
	err   *error
}

func (askSource) Name() string { return "github" }

func (askSource) Tasks(context.Context, string) ([]route.Task, error) { return nil, nil }

func (askSource) Owns(ref string) bool { return strings.HasPrefix(ref, "#") }

func (askSource) Done(context.Context, string, string) error { return nil }

func (s askSource) Labelled(context.Context, string, string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), *s.asked...), *s.err
}

// askingSite is approvedSite with #42's description closing #7 (or
// "Part of #7" when partOf), and its tasks read from an askSource whose
// asked list and read error the returned set changes (then the router
// reads again, as after a webhook).
func askingSite(t *testing.T, partOf bool) (*Server, *prHost, func(asked []string, err error)) {
	t.Helper()
	app, h := approvedSite(t, true)
	h.mu.Lock()
	h.body = "Closes #7"
	if partOf {
		h.body = "Part of #7"
	}
	h.mu.Unlock()
	var mu sync.Mutex
	var asked []string
	var readErr error
	app.Router.TaskSources = []route.TaskSource{askSource{mu: &mu, asked: &asked, err: &readErr}}
	set := func(a []string, err error) {
		mu.Lock()
		asked, readErr = a, err
		mu.Unlock()
		app.Router.Invalidate("acme/app")
	}
	return app, h, set
}

// A pull request that closes a task waiting for an answer (the question
// label) isn't merged by Mergepace; once the label is removed the next
// check merges it, with no other step (#2152).
func TestMergepaceMergesWaitsForTheQuestion(t *testing.T) {
	t.Parallel()

	app, h, set := askingSite(t, false)
	set([]string{"#7"}, nil)
	app.runCheck(context.Background(), "acme/app", 42, 0)
	if got := merges(h); len(got) != 0 {
		t.Fatalf("merged while #7 waits for an answer: %v", got)
	}
	set(nil, nil) // the label removed
	app.runCheck(context.Background(), "acme/app", 42, 0)
	if got := merges(h); !reflect.DeepEqual(got, []string{"PUT squash abc123"}) {
		t.Fatalf("label removed: merges %v, want one", got)
	}
}

// Another task's question doesn't hold it.
func TestMergepaceMergesOtherTasksQuestion(t *testing.T) {
	t.Parallel()

	app, h, set := askingSite(t, false)
	set([]string{"#8"}, nil)
	app.runCheck(context.Background(), "acme/app", 42, 0)
	if got := merges(h); len(got) != 1 {
		t.Fatalf("#8 asked, #42 closes #7: merges %v, want one", got)
	}
}

// When which tasks carry the question label can't be read (and never
// was), Mergepace doesn't merge (fail closed) and marks nothing tried: the
// next check, once it can read them, merges.
func TestMergepaceMergesQuestionUnreadable(t *testing.T) {
	t.Parallel()

	app, h, set := askingSite(t, false)
	set(nil, errors.New("no access to issues"))
	app.runCheck(context.Background(), "acme/app", 42, 0)
	if got := merges(h); len(got) != 0 {
		t.Fatalf("merged while the question label couldn't be read: %v", got)
	}
	app.mu.Lock()
	_, tried := app.mergeTried[checkKey("acme/app", 42)+"@abc123"]
	app.mu.Unlock()
	if tried {
		t.Fatal("marked tried while held")
	}
	set(nil, nil)
	app.runCheck(context.Background(), "acme/app", 42, 0)
	if got := merges(h); len(got) != 1 {
		t.Fatalf("readable again: merges %v, want one", got)
	}
}

// A "Part of #N" pull request is partial work: its task's question
// doesn't hold it.
func TestMergepaceMergesPartOfWhileAsked(t *testing.T) {
	t.Parallel()

	app, h, set := askingSite(t, true)
	set([]string{"#7"}, nil)
	app.runCheck(context.Background(), "acme/app", 42, 0)
	if got := merges(h); len(got) != 1 {
		t.Fatalf("Part of #7: merges %v, want one", got)
	}
}

// questionHeld reads only the tasks the pull request closes: none is no
// read and no hold.
func TestQuestionHeldReadsClosedTasksOnly(t *testing.T) {
	t.Parallel()

	app, _, set := askingSite(t, false)
	set(nil, errors.New("no access to issues"))
	ans := mergeAnswer{Repo: "acme/app", PR: 42, tasks: []string{"claude/x", "#7"}}
	if app.questionHeld(context.Background(), ans) {
		t.Fatal("held with no task it closes")
	}
	ans.closes = []string{"#7"}
	if !app.questionHeld(context.Background(), ans) {
		t.Fatal("not held while the label couldn't be read")
	}
}

// In Watch only, a pull request Full would hold for a question is not
// recorded as "would have merged" (#3437); one with no question is.
func TestWatchWouldMergeSkipsQuestionHeld(t *testing.T) {
	t.Parallel()

	app, _, set := askingSite(t, false)
	setModeForTest(t, app, "acme/app", settings.ModeWatch)
	set([]string{"#7"}, nil)
	would := func() int {
		n := 0
		for _, e := range app.Events.Recent("acme/app", events.KeepPerRepo) {
			if e.Kind == events.WouldHave && e.PR == 42 {
				n++
			}
		}
		return n
	}
	ans := mergeAnswer{Repo: "acme/app", PR: 42, Head: "abc123", byAgent: true, closes: []string{"#7"}}
	app.modeHold(context.Background(), ans, true)
	if n := would(); n != 0 {
		t.Fatalf("recorded %d would-have events while #7 waits for an answer", n)
	}
	set(nil, nil)
	app.modeHold(context.Background(), ans, true)
	if n := would(); n != 1 {
		t.Fatalf("label removed: %d would-have events, want 1", n)
	}
}
