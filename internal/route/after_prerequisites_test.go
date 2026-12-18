package route

import (
	"context"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/github"
)

func TestParseAfter(t *testing.T) {
	t.Parallel()
	cases := []struct {
		body string
		want []string
	}{
		{"no order here", nil},
		{"After: #31", []string{"#31"}},
		{"after: #31", []string{"#31"}},
		{"DEPENDS ON: #31, #40", []string{"#31", "#40"}},
		{"Depends on #31 and #40", []string{"#31", "#40"}},
		{"- **After:** #31, #32", []string{"#31", "#32"}},
		{"After: #31 merges, then #50", []string{"#31", "#50"}}, // every ref outside a note counts (#3146)
		{"After: #1 merges first", []string{"#1"}},
		{"After: #1 (see #2's discussion)", []string{"#1"}}, // refs in a note are the note's
		{"After: #1 (note), #2", []string{"#1", "#2"}},
		{"After: #3118 (holds decide.go), #3077", []string{"#3118", "#3077"}},
		{"After: #1 (a (nested) note #9), #2", []string{"#1", "#2"}},
		{"After: #1 (a note still open #9, #2", []string{"#1"}},
		{"After: #1 stray) #2", []string{"#1", "#2"}}, // a stray ")" closes nothing
		{"After: #1 merges; #2's PR too", []string{"#1", "#2"}},
		{"After: #3148, #3145 (planner: PR #3148 holds route.go; #3145's claim). Was: #3148", []string{"#3148", "#3145"}},
		{"After: #81, #83, #84 (#84 also changes route.go; #99 is context)", []string{"#81", "#83", "#84"}},
		{"After: #31.", []string{"#31"}},
		{"After: `#31`", []string{"#31"}},
		{"After: #31\nsome text\nDepends on: #40, #31", []string{"#31", "#40"}},
		{"Do this after #31 merges", nil},   // not a line of its own
		{"After the review, see #31", nil},  // no ref right after
		{"Afterwards: #31", nil},            // another word
		{"After: acme/app#31, #32", nil},    // other repositories aren't refs yet
		{"After: #0, #31", []string{"#31"}}, // #0 is no issue; #31 still counts
		{"After: #1234567890", nil},         // too long
		{"After: none", nil},                // nothing to wait for
		{"After: #1 #2 #3 #4 #5 #6 #7 #8 #9 #10 #11 #12", []string{"#1", "#2", "#3", "#4", "#5", "#6", "#7", "#8", "#9", "#10"}},
		{"After: none, see #31", nil},     // the text doesn't start with a ref
		{"After: the review of #31", nil}, // nor here
		{"Depends on how #31 goes", nil},  // nor here
	}
	for _, c := range cases {
		if got := ParseAfter(c.body); !reflect.DeepEqual(got, c.want) {
			t.Errorf("ParseAfter(%q) = %v, want %v", c.body, got, c.want)
		}
	}
}

func TestNextWithoutPrerequisites(t *testing.T) {
	sf := &stateFake{fake: orderFake("")}
	r := newRouter(t, sf.fake)
	r.Src = sf
	if res := next(t, r, "builder-1"); res.Task == nil || res.Task.Ref != "#20" {
		t.Fatalf("got %+v, want #20", res)
	}
	if sf.reads != 0 {
		t.Fatalf("read %d issues for tasks that wait for nothing", sf.reads)
	}
}

func TestNextSkipsTaskWithOpenPrerequisite(t *testing.T) {
	sf := &stateFake{fake: orderFake("After: #31"), states: map[int]string{31: "open"}}
	r := newRouter(t, sf.fake)
	r.Src = sf
	res := next(t, r, "builder-1")
	if res.Task == nil || res.Task.Ref != "#21" {
		t.Fatalf("got %+v, want #21", res)
	}
	if len(res.Skipped) != 1 || res.Skipped[0].Task != "#20" || res.Skipped[0].With != "waits for #31" {
		t.Fatalf("skipped = %+v", res.Skipped)
	}
	q, err := r.Queue(context.Background(), "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if len(q.Tasks) != 1 || q.Tasks[0].Ref != "#20" || q.Tasks[0].WaitsFor != "#31" || q.Ready != 0 {
		t.Fatalf("queue = %+v, ready %d", q.Tasks, q.Ready)
	}
	// One read per ref, reused while the task list is.
	if sf.reads != 1 {
		t.Fatalf("read #31 %d times, want 1", sf.reads)
	}
	// Once every free task waits, the answer says why.
	res = next(t, r, "builder-2")
	if res.Status != Wait || !strings.Contains(res.Reason, "waits for other tasks") {
		t.Fatalf("got %s %q", res.Status, res.Reason)
	}
}

func TestNextGivesTaskWhosePrerequisiteIsClosed(t *testing.T) {
	sf := &stateFake{fake: orderFake("After: #31"), states: map[int]string{31: "closed"}}
	r := newRouter(t, sf.fake)
	r.Src = sf
	if res := next(t, r, "builder-1"); res.Task == nil || res.Task.Ref != "#20" || len(res.Skipped) != 0 {
		t.Fatalf("got %+v, want #20", res)
	}
}

func TestPrerequisiteClosedAfterInvalidate(t *testing.T) {
	sf := &stateFake{fake: orderFake("After: #31"), states: map[int]string{31: "open"}}
	r := newRouter(t, sf.fake)
	r.Src = sf
	ctx := context.Background()
	if q, _ := r.Queue(ctx, "acme/app"); q.Tasks[0].WaitsFor != "#31" {
		t.Fatalf("queue = %+v", q.Tasks)
	}
	sf.states[31] = "closed" // #31 merged; its webhook invalidates
	r.Invalidate("acme/app")
	if q, _ := r.Queue(ctx, "acme/app"); q.Tasks[0].WaitsFor != "" {
		t.Fatalf("queue after #31 closed = %+v", q.Tasks)
	}
}

func TestPrerequisiteInTheTaskListIsOpen(t *testing.T) {
	f := orderFake("After: #21")
	sf := &stateFake{fake: f}
	r := newRouter(t, f)
	r.Src = sf
	if res := next(t, r, "builder-1"); res.Task == nil || res.Task.Ref != "#21" {
		t.Fatalf("got %+v, want #21", res)
	}
	if sf.reads != 0 {
		t.Fatalf("read %d issues; a ready task is open without a read", sf.reads)
	}
}

func TestPrerequisiteThatIsAnOpenPullRequest(t *testing.T) {
	f := orderFake("After: #36")
	f.open = []github.PullRequest{{Number: 36}}
	f.files = map[int][]string{36: {"z/x.go"}}
	r := newRouter(t, f)
	r.Src = &listFake{fake: f} // the open issue list leaves pull requests out
	if res := next(t, r, "builder-1"); res.Task == nil || res.Task.Ref != "#21" {
		t.Fatalf("got %+v, want #21", res)
	}
}

// A prerequisite that is an open pull request the router doesn't count as
// work in flight (here: missing from the open pull request list) still
// keeps the task waiting, because the git host says it's open.
func TestPrerequisiteThatIsAnOpenPullRequestNotInFlight(t *testing.T) {
	sf := &stateFake{fake: orderFake("After: #96"), states: map[int]string{96: "open"}}
	r := newRouter(t, sf.fake)
	r.Src = sf
	res := next(t, r, "builder-1")
	if res.Task == nil || res.Task.Ref != "#21" {
		t.Fatalf("got %+v, want #21", res)
	}
	if len(res.Skipped) != 1 || res.Skipped[0].Task != "#20" || res.Skipped[0].With != "waits for #96" {
		t.Fatalf("skipped = %+v", res.Skipped)
	}
}

func TestPrerequisitesWaitingForEachOther(t *testing.T) {
	f := orderFake("After: #21")
	f.issues[1].Body = "Paths: c/**\nDepends on: #20"
	f.issues = append(f.issues, github.Issue{Number: 22, Title: "After the cycle", Body: "Paths: d/**\nAfter: #21"})
	f.issues = append(f.issues, github.Issue{Number: 23, Title: "Free", Body: "Paths: e/**"})
	r := newRouter(t, f)
	r.Src = &stateFake{fake: f}
	res := next(t, r, "builder-1")
	if res.Task == nil || res.Task.Ref != "#23" {
		t.Fatalf("got %+v, want #23", res)
	}
	q, err := r.Queue(context.Background(), "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, t := range q.Tasks {
		got[t.Ref] = t.WaitsFor
	}
	want := map[string]string{"#20": "each other: #20, #21", "#21": "each other: #20, #21", "#22": "#21"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("queue waits = %v, want %v", got, want)
	}
}

func TestPrerequisiteThatCantBeRead(t *testing.T) {
	sf := &stateFake{fake: orderFake("After: #404"), states: map[int]string{}}
	r := newRouter(t, sf.fake)
	r.Src = sf
	res := next(t, r, "builder-1")
	if res.Task == nil || res.Task.Ref != "#21" {
		t.Fatalf("got %+v, want #21", res)
	}
	if res.Skipped[0].With != "waits for #404 (can't read it)" {
		t.Fatalf("skipped = %+v", res.Skipped)
	}
}

func TestSeveralPrerequisitesOnOneLine(t *testing.T) {
	sf := &stateFake{fake: orderFake("After: #31, #32, #33, #34"),
		states: map[int]string{31: "closed", 32: "open", 33: "closed"}}
	r := newRouter(t, sf.fake)
	r.Src = sf
	q, err := r.Queue(context.Background(), "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if w := q.Tasks[0].WaitsFor; w != "#32, #34 (can't read it)" {
		t.Fatalf("waits for %q", w)
	}
	// All done: it can start.
	sf.states[32], sf.states[34] = "closed", "closed"
	r.Invalidate("acme/app")
	if q, _ := r.Queue(context.Background(), "acme/app"); q.Tasks[0].WaitsFor != "" {
		t.Fatalf("waits for %q once all are closed", q.Tasks[0].WaitsFor)
	}
}

func TestPrerequisiteReadsAreCapped(t *testing.T) {
	f := orderFake("")
	f.issues = nil
	states := map[int]string{}
	for i := 0; i < 5; i++ {
		body := "After: #101, #102, #103, #104, #105, #106, #107, #108, #109, #110"
		f.issues = append(f.issues, github.Issue{Number: 1 + i, Body: strings.ReplaceAll(body, "#1", "#"+string(rune('1'+i)))})
	}
	for n := 100; n < 600; n++ {
		states[n] = "closed"
	}
	sf := &stateFake{fake: f, states: states}
	r := newRouter(t, f)
	r.Src = sf
	r.Queue(context.Background(), "acme/app")
	if sf.reads != maxStateReads {
		t.Fatalf("one decision read %d issues, want the cap %d", sf.reads, maxStateReads)
	}
}

// More prerequisites than the cap: closed ones are remembered for
// closedFor, so later decisions read the refs not read yet, and every task
// whose prerequisites are all closed becomes free, even minutes apart (past
// the task list's age). An open ref is read again.
func TestPrerequisitesPastTheCapAreLearned(t *testing.T) {
	f := orderFake("")
	f.issues = nil
	states := map[int]string{}
	for i := 0; i < 5; i++ {
		refs := []string{}
		for j := 0; j < 10; j++ {
			n := 100 + i*10 + j
			refs = append(refs, "#"+strconv.Itoa(n))
			states[n] = "closed"
		}
		f.issues = append(f.issues, github.Issue{Number: 1 + i, Title: "Task", Body: "Paths: p" + strconv.Itoa(i) + "/**\nAfter: " + strings.Join(refs, ", ")})
	}
	states[149] = "open" // the last task's last ref
	sf := &stateFake{fake: f, states: states}
	r := newRouter(t, f)
	r.Src = sf
	clock := time.Now()
	r.Now = func() time.Time { return clock }
	waits := func() map[int]string {
		r.Invalidate("acme/app")
		q, err := r.Queue(context.Background(), "acme/app")
		if err != nil {
			t.Fatal(err)
		}
		out := map[int]string{}
		for _, task := range q.Tasks {
			out[task.Number] = task.WaitsFor
		}
		return out
	}
	var w map[int]string
	for i := 0; i < 3; i++ {
		w = waits()
		clock = clock.Add(2 * time.Minute) // past the task list's age
	}
	for n := 1; n <= 4; n++ {
		if w[n] != "" {
			t.Errorf("#%d waits for %q after three decisions, want nothing (all closed)", n, w[n])
		}
	}
	if w[5] != "#149" {
		t.Errorf("#5 waits for %q, want #149", w[5])
	}
	// A reopened prerequisite (the "reopened" webhook: Invalidate, then
	// RestoreTask) holds its task again at once.
	states[101] = "open"
	r.Invalidate("acme/app")
	r.RestoreTask("acme/app", 101)
	if w := waits(); w[1] != "#101" {
		t.Fatalf("#1 waits for %q after #101 was reopened, want #101", w[1])
	}
	states[101] = "closed"
	// Once the closed states are older than closedFor they are read again.
	before := sf.reads
	clock = clock.Add(closedFor)
	waits()
	if sf.reads == before {
		t.Fatal("closed states weren't read again after closedFor")
	}
}

func TestPrerequisitesFromTheOpenList(t *testing.T) {
	f := orderFake("After: #31, #32")
	lf := &listFake{fake: f, all: []github.Issue{{Number: 31}, {Number: 20}, {Number: 21}}}
	r := newRouter(t, f)
	r.Src = lf
	ctx := context.Background()
	q, err := r.Queue(ctx, "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	// #31 is open; #32 isn't in the list, so it is done.
	if w := q.Tasks[0].WaitsFor; w != "#31" {
		t.Fatalf("waits for %q, want #31", w)
	}
	r.Queue(ctx, "acme/app")
	if lf.allReads != 1 {
		t.Fatalf("open list read %d times, want 1", lf.allReads)
	}
	// A failed read can't tell: the task waits.
	lf.allErr = errors.New("host down")
	r.Invalidate("acme/app")
	q, _ = r.Queue(ctx, "acme/app")
	if w := q.Tasks[0].WaitsFor; w != "#31 (can't read it), #32 (can't read it)" {
		t.Fatalf("waits for %q", w)
	}
	if lf.allReads != 2 {
		t.Fatalf("open list read %d times in one failed decision, want 2 in all", lf.allReads)
	}
}

func TestStatesAreBounded(t *testing.T) {
	sf := &stateFake{fake: orderFake(""), states: map[int]string{}}
	r := newRouter(t, sf.fake)
	r.Src = sf
	for n := 1; n <= maxStates+5; n++ {
		l := &stateLookup{r: r, ctx: context.Background(), repo: "acme/app", budget: 1}
		l.state(n)
	}
	if got := len(r.repoStates("acme/app")); got != maxStates+5 {
		t.Fatalf("%d states remembered, want %d", got, maxStates+5)
	}
}

func TestMoreThanMaxAfterRefsIsNotHandedOut(t *testing.T) {
	t.Parallel()
	sf := &stateFake{fake: orderFake(afterLineOf(MaxAfter + 1)), states: map[int]string{}}
	for i := 101; i <= 100+MaxAfter; i++ {
		sf.states[i] = "closed" // the first 10 are done; the 11th is not read
	}
	sf.states[101+MaxAfter] = "open"
	r := newRouter(t, sf.fake)
	r.Src = sf
	res := next(t, r, "builder-1")
	if res.Task == nil || res.Task.Ref != "#21" {
		t.Fatalf("got %+v, want #21", res)
	}
	if len(res.Skipped) != 1 || res.Skipped[0].Task != "#20" || res.Skipped[0].With != afterManyReason {
		t.Fatalf("skipped = %+v", res.Skipped)
	}
	if !strings.Contains(afterManyReason, "more than 10 tasks") {
		t.Fatalf("reason = %q", afterManyReason)
	}
}
