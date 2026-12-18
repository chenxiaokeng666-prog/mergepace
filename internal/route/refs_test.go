package route

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/lease"
	"github.com/mergepace/mergepace/internal/store"
)

func TestClosingRefs(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		text string
		want []string
	}{
		// Each keyword, in each form.
		{"close #1 closes #2 closed #3", []string{"#1", "#2", "#3"}},
		{"fix #1 fixes #2 fixed #3", []string{"#1", "#2", "#3"}},
		{"resolve #1 resolves #2 resolved #3", []string{"#1", "#2", "#3"}},
		{"Done #4", []string{"#4"}},
		// Each source's form.
		{"Fixes LIN-482, closes mp-7f3c1a and resolves #12", []string{"LIN-482", "mp-7f3c1a", "#12"}},
		// Colon, case and spaces.
		{"FIXES: LIN-1\ndone:  mp-abc123\nClosed : #7\nfixes:#8", []string{"LIN-1", "mp-abc123", "#7"}}, // a space after the colon
		// Word boundaries.
		{"Fixes prefix#12", nil},
		{"Fixes LIN-482x", []string{"LIN-482x"}}, // the whole word, never LIN-482
		{"Fixes #12a and #13", nil},
		{"fixes LIN-1/2, fixes octo@x", nil},
		// A project-qualified ref (a tracker that numbers issues per project).
		{"Fixes acme/app#4, closes a/b/c-d.e#012: done", []string{"acme/app#4", "a/b/c-d.e#12"}},
		{"Fixes acme/app#4a, fixes acme/app#, fixes /app#4, fixes acme/app#0, fixes acme/app#1234567890", nil},
		{"Fixes acme/app#4/x and acme/app#5.", []string{"acme/app#4"}},
		{"Fixes " + strings.Repeat("a", 60) + "/p#1, fixes " + strings.Repeat("a", 300) + "/p#1", []string{strings.Repeat("a", 60) + "/p#1"}},
		{"prefixes #12 undone LIN-1 bugfix #3", nil},
		{"Fixes LIN-1. Done (LIN-2)", []string{"LIN-1"}},
		{"Fixes LIN-1, LIN-2", []string{"LIN-1"}},
		// Punctuation after a ref ends it; "#" refs end as GitHub's always
		// have (any non-word character).
		{"Fixes #12: the bug", []string{"#12"}},
		{"Fixes #12.", []string{"#12"}},
		{"Fixes #12/x, closes #5-ish", []string{"#12", "#5"}},
		{"Fixes LIN-482: login", []string{"LIN-482"}},
		{"Closes LIN-482:", []string{"LIN-482"}},
		{"Fixes mergepace:docs-12, fixes LIN-1:x", nil},
		// "#" refs are numbers; repeats count once.
		{"Fixes #012, fixes #12, fixes #0, done LIN-1 done LIN-1", []string{"#12", "LIN-1"}},
		// Prose: candidates only (KnownRefs keeps those that exist).
		{"Fixes the login bug", []string{"the"}},
		// Too long for any source's ref.
		{"Fixes " + strings.Repeat("a", 51), nil},
		{"Fixes " + strings.Repeat("a", 50), []string{strings.Repeat("a", 50)}},
	} {
		got := ClosingRefs(c.text)
		if len(got) == 0 && len(c.want) == 0 {
			continue
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("ClosingRefs(%q) = %q, want %q", c.text, got, c.want)
		}
	}
}

// At most MaxClosingRefs refs: the 51st isn't read.
func TestClosingRefsCap(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	for i := 1; i <= 51; i++ {
		fmt.Fprintf(&b, "Fixes T-%d\n", i)
	}
	got := ClosingRefs(b.String())
	if len(got) != MaxClosingRefs || got[0] != "T-1" || got[49] != "T-50" {
		t.Fatalf("got %d refs (%v), want T-1 to T-50", len(got), got)
	}
}

// countingSource is a TaskSource with fixed tasks that counts its reads and
// Done calls.
type countingSource struct {
	name  string
	owns  func(string) bool
	tasks []string
	err   error
	reads int
	done  []string
}

func (s *countingSource) Name() string         { return s.name }
func (s *countingSource) Owns(ref string) bool { return s.owns(ref) }
func (s *countingSource) Tasks(context.Context, string) ([]Task, error) {
	s.reads++
	if s.err != nil {
		return nil, s.err
	}
	var out []Task
	for _, ref := range s.tasks {
		out = append(out, Task{Ref: ref, SourceName: s.name})
	}
	return out, nil
}
func (s *countingSource) Done(_ context.Context, _, ref string) error {
	s.done = append(s.done, ref)
	return nil
}

func TestEndMerged(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRouter(t, baseFake())
	m := &memTasks{}
	b, _, _ := newBuiltin(m)
	b.Invalidate = r.Invalidate
	// A tracker whose refs look like the built-in list's: it is first, but
	// doesn't have LIN-482, so Done goes to the list, which does.
	other := &countingSource{name: "linear", owns: builtinRef.MatchString, tasks: []string{"ABC-1"}}
	r.TaskSources = []TaskSource{GitHubIssues{}, other, b}
	b.Others = []TaskSource{GitHubIssues{}}
	r.Config.Tasks.Sources = []string{config.SourceGitHub, "linear", config.SourceBuiltin}
	if _, err := b.Put(ctx, "acme/app", "octo", TaskInput{Ref: "LIN-482", Title: "Login", Paths: []string{"a/**"}}); err != nil {
		t.Fatal(err)
	}
	claims := map[string]string{}
	for i, task := range []string{"#7", "LIN-482", "loose-task", "kept-1"} {
		l, err := r.Leases.Grant("acme/app", fmt.Sprintf("a%d", i), task, []string{fmt.Sprintf("p%d/**", i)}, time.Hour, r.now())
		if err != nil {
			t.Fatal(err)
		}
		claims[task] = l.ID
	}
	refs := ClosingRefs("Fixes #7, done LIN-482, closes ABC-1, resolves loose-task. Fixes the login bug. Fixes NOPE-9")
	known, err := r.KnownRefs(ctx, "acme/app", refs)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, k := range known {
		names = append(names, k.Ref)
	}
	if want := []string{"#7", "LIN-482", "ABC-1", "loose-task"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("KnownRefs = %v, want %v (no task or claim on the, NOPE-9)", names, want)
	}
	if other.reads != 1 {
		t.Fatalf("the tracker was read %d times, want once", other.reads)
	}

	released, err := r.EndMerged(ctx, "acme/app", refs)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"LIN-482", "loose-task"}; !reflect.DeepEqual(released, want) {
		t.Fatalf("released %v, want %v", released, want)
	}
	held := map[string]bool{}
	for _, l := range r.Leases.AllActive(r.now()) {
		held[l.Task] = true
	}
	// #7 is GitHub's: its issues closed event releases it, as before.
	if !held["#7"] || !held["kept-1"] || held["LIN-482"] || held["loose-task"] {
		t.Fatalf("held after the merge: %v", held)
	}
	if !reflect.DeepEqual(other.done, []string{"ABC-1"}) {
		t.Fatalf("tracker Done: %v, want ABC-1 only", other.done)
	}
	// The agents of the claims it ended are told the work merged (#2752).
	for _, task := range []string{"LIN-482", "loose-task"} {
		if e, ok, err := r.Leases.Ended(claims[task], r.now()); err != nil || !ok || e.Reason != lease.EndPRMerged {
			t.Errorf("%s's end record: %+v %v %v, want %s", task, e, ok, err, lease.EndPRMerged)
		}
	}
	if got := m.tasks[m.key("acme/app", "LIN-482")]; got.State != store.OwnTaskDone {
		t.Fatalf("LIN-482 is %q, want done", got.State)
	}

	// Again (a redelivery): nothing more happens.
	if released, err := r.EndMerged(ctx, "acme/app", refs); err != nil || len(released) != 0 {
		t.Fatalf("again: %v, %v", released, err)
	}
	if len(other.done) != 2 { // ABC-1 is still among its tasks: Done is safe to repeat
		t.Fatalf("tracker Done: %v", other.done)
	}
}

// A source off for the repository isn't read and gets no Done; a source
// that can't be read fails the whole call, so nothing is half done.
func TestEndMergedOffAndFailing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRouter(t, baseFake())
	m := &memTasks{}
	b, _, _ := newBuiltin(m)
	r.TaskSources = []TaskSource{GitHubIssues{}, b}
	if _, err := b.Put(ctx, "acme/app", "octo", TaskInput{Ref: "LIN-482", Title: "Login", Paths: []string{"a/**"}}); err != nil {
		t.Fatal(err)
	}
	// The list is off by default.
	if released, err := r.EndMerged(ctx, "acme/app", []string{"LIN-482"}); err != nil || len(released) != 0 {
		t.Fatalf("off: %v, %v", released, err)
	}
	if got := m.tasks[m.key("acme/app", "LIN-482")]; got.State != store.OwnTaskOpen {
		t.Fatalf("a list that is off was marked done: %q", got.State)
	}

	broken := &countingSource{name: "linear", owns: builtinRef.MatchString, err: errors.New("down")}
	r.TaskSources = []TaskSource{GitHubIssues{}, broken}
	r.Config.Tasks.Sources = []string{"linear"}
	if _, err := r.Leases.Grant("acme/app", "a", "LIN-482", []string{"a/**"}, time.Hour, r.now()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.EndMerged(ctx, "acme/app", []string{"LIN-482"}); err == nil {
		t.Fatal("a source that can't be read: no error")
	}
	if len(r.Leases.AllActive(r.now())) != 1 {
		t.Fatal("a claim was released on half a read")
	}

	// Only "#" refs: no source and no claim is read.
	if known, err := r.KnownRefs(ctx, "acme/app", []string{"#3"}); err != nil || len(known) != 1 || broken.reads != 1 {
		t.Fatalf("# refs: %v, %v, %d reads", known, err, broken.reads)
	}
}
