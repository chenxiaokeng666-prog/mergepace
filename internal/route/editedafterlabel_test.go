package route

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/github"
)

// textsFake is a TaskTextStore in memory; err, when set, fails reads.
type textsFake struct {
	mu   sync.Mutex
	rows map[string]TaskText // task → row
	err  error
	seen int // SeenTaskTexts calls that saved something
}

func (f *textsFake) TaskTexts(_ context.Context, repo string, tasks []string) (map[string]TaskText, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	out := map[string]TaskText{}
	for _, t := range tasks {
		if r, ok := f.rows[t]; ok {
			out[t] = r
		}
	}
	return out, nil
}

func (f *textsFake) SeenTaskTexts(_ context.Context, _ string, texts map[string]string, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.rows == nil {
		f.rows = map[string]TaskText{}
	}
	for t, k := range texts {
		if _, ok := f.rows[t]; !ok {
			f.rows[t] = TaskText{Approved: k}
			f.seen++
		}
	}
	return nil
}

func (f *textsFake) ApproveTaskText(_ context.Context, _, task, key, by string, at, hostAt time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.rows == nil {
		f.rows = map[string]TaskText{}
	}
	f.rows[task] = TaskText{Approved: key, ApprovedBy: by, ApprovedAt: at, ApprovedHostAt: hostAt}
	return nil
}

func (f *textsFake) HoldTaskText(_ context.Context, _, task, by string, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.rows == nil {
		f.rows = map[string]TaskText{}
	}
	r := f.rows[task]
	r.Held, r.EditedBy = true, by
	f.rows[task] = r
	return nil
}

// editedFake: #50 and #51 are free tasks with plain Paths.
func editedFake() *fake {
	return &fake{
		issues: []github.Issue{
			{Number: 50, Title: "First", Body: "Paths: a/**", CreatedAt: now.Add(-2 * time.Minute)},
			{Number: 51, Title: "Second", Body: "Paths: b/**", CreatedAt: now.Add(-time.Minute)},
		},
		recent: []github.PullRequest{merged(1), merged(1.5), merged(2)},
	}
}

func editedRouter(t *testing.T, f *fake, texts *textsFake) *Router {
	t.Helper()
	r := newRouter(t, f)
	r.TaskTexts = texts
	r.Log = slog.New(slog.DiscardHandler)
	return r
}

// A task edited after it was labelled by someone without write access (the
// webhook saved the hold), or whose text changed while no delivery said who
// changed it, isn't handed out or claimed: the skip says edited_after_label
// and names the editor, or "someone".
func TestEditedAfterLabelHeld(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, c := range []struct {
		name string
		row  TaskText
		who  string
	}{
		{"edited by an outsider", TaskText{Approved: TextKey("Paths: a/**"), Held: true, EditedBy: "mallory"}, "Edited by mallory after it was labelled"},
		{"changed with no delivery", TaskText{Approved: TextKey("Paths: a/x.go")}, "Edited by someone after it was labelled"},
		{"an editor that isn't a login", TaskText{Held: true, EditedBy: "<b>x</b>"}, "Edited by someone after it was labelled"},
	} {
		texts := &textsFake{rows: map[string]TaskText{"#50": c.row}}
		r := editedRouter(t, editedFake(), texts)
		res := next(t, r, "builder-1")
		if res.Task == nil || res.Task.Ref != "#51" {
			t.Fatalf("%s: got %+v, want #51 (#50 held)", c.name, res)
		}
		s := skipOf(res, "#50")
		if s == nil || s.Kind != SkipEditedAfterLabel || !strings.HasPrefix(s.With, c.who) || !strings.Contains(s.With, "re-adds the label") {
			t.Fatalf("%s: skip %+v", c.name, s)
		}
		if n := s.Held(); len(n) != 1 || n[0].Detail != SkipEditedAfterLabel || n[0].Key != SkipEditedAfterLabel+" "+TextKey("Paths: a/**") {
			t.Fatalf("%s: held notes %+v", c.name, n)
		}
		cl, err := r.Claim(ctx, "acme/app", "builder-2", "#50", []string{"a/x.go"})
		if err != nil {
			t.Fatal(err)
		}
		if cl.Status != Wait || cl.Lease != nil || !strings.Contains(cl.Reason, c.who) {
			t.Fatalf("%s: claim %+v", c.name, cl)
		}
		if s := skipOf(cl, "#50"); s == nil || s.Kind != SkipEditedAfterLabel {
			t.Fatalf("%s: claim skip %+v", c.name, cl.Skipped)
		}
		if sc, ok := startClaimOf(cl); !ok || !sc.HeldPerson {
			t.Fatalf("%s: start claim %+v, %v", c.name, sc, ok)
		}
		// The queue counts it as waiting, with the same words, and the
		// dispatcher sees it held for a person.
		q, err := r.Queue(ctx, "acme/app")
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, x := range q.Tasks {
			if x.Ref == "#50" {
				found = true
				if !strings.HasPrefix(x.WaitsFor, c.who) {
					t.Fatalf("%s: queue waits for %q", c.name, x.WaitsFor)
				}
			}
		}
		if !found {
			t.Fatalf("%s: #50 not in the queue: %+v", c.name, q.Tasks)
		}
		held, err := r.HeldForPerson(ctx, "acme/app", []string{"#50", "#51"})
		if err != nil || !held["#50"] || held["#51"] {
			t.Fatalf("%s: held for a person %v, %v", c.name, held, err)
		}
	}
}

// Right after a writer edits a task, the cached list still has its text
// from before the edit: that isn't an edit after the approval, so the task
// isn't held and no hold is recorded (#5374). An outside edit after the
// approval still holds it, whether the webhook saw it or only the text
// shows it, and so does a text whose approval or change time isn't known
// (fail closed). The listed time is compared with the git host's time of
// the approved text, never with the approval's own time (the server's clock
// for an Accept press): with the server's clock ahead, an outside edit
// just after the Accept still holds it (#5503).
func TestEditedAfterLabelWritersEditNotHeld(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	listed, edited := now.Add(-time.Hour), now.Add(-time.Minute)
	serverAhead := edited.Add(5 * time.Minute) // the server's clock at the press, ahead of the git host's
	oldText, newText, outside := "Paths: a/**", "Paths: a/**, docs/**", "Paths: a/**, .github/**"
	approved := TaskText{Approved: TextKey(newText), ApprovedBy: "octo", ApprovedAt: edited, ApprovedHostAt: edited}
	with := func(f func(*TaskText)) TaskText {
		r := approved
		f(&r)
		return r
	}
	for _, c := range []struct {
		name    string
		updated time.Time // the listed issue's updated_at
		body    string    // the listed issue's text
		row     TaskText
		held    bool
	}{
		{"writer's edit the list hasn't read", listed, oldText, approved, false},
		{"writer's edit, Accept's server clock ahead", listed, oldText, with(func(r *TaskText) { r.ApprovedAt = serverAhead }), false},
		{"outside edit after it, no delivery", now, outside, approved, true},
		{"outside edit in the same second", edited, outside, approved, true},
		{"outside edit after Accept, server clock ahead", edited.Add(30 * time.Second), outside, with(func(r *TaskText) { r.ApprovedAt = serverAhead }), true},
		{"outside edit the webhook saw", listed, oldText, with(func(r *TaskText) { r.Held, r.EditedBy = true, "mallory" }), true},
		{"saved as first read, no person", listed, oldText, with(func(r *TaskText) { r.ApprovedBy = "" }), true},
		{"approval times not known", listed, oldText, with(func(r *TaskText) { r.ApprovedAt, r.ApprovedHostAt = time.Time{}, time.Time{} }), true},
		{"git host's time of the approved text not known", listed, oldText, with(func(r *TaskText) { r.ApprovedHostAt = time.Time{} }), true},
		{"change time not known", time.Time{}, oldText, approved, true},
	} {
		f := editedFake()
		f.issues[0].Body, f.issues[0].UpdatedAt = c.body, c.updated
		texts := &textsFake{rows: map[string]TaskText{"#50": c.row}}
		r := editedRouter(t, f, texts)
		res := next(t, r, "builder-1")
		s := skipOf(res, "#50")
		if !c.held {
			if res.Task == nil || res.Task.Ref != "#50" || s != nil {
				t.Fatalf("%s: got %+v, skip %+v; want #50 handed out, not held", c.name, res, s)
			}
			continue
		}
		if res.Task == nil || res.Task.Ref != "#51" || s == nil || s.Kind != SkipEditedAfterLabel || len(s.Held()) != 1 {
			t.Fatalf("%s: got %+v, skip %+v; want #50 held", c.name, res, s)
		}
		cl, err := r.Claim(ctx, "acme/app", "builder-2", "#50", []string{"a/x.go"})
		if err != nil {
			t.Fatal(err)
		}
		if cl.Status != Wait || cl.Lease != nil {
			t.Fatalf("%s: claim %+v", c.name, cl)
		}
	}
}

// When the saved texts can't be read, every task from the git host is held
// (fail closed), and so is a claim.
func TestEditedAfterLabelUnreadHolds(t *testing.T) {
	t.Parallel()
	texts := &textsFake{err: errors.New("database down")}
	r := editedRouter(t, editedFake(), texts)
	res := next(t, r, "builder-1")
	if res.Task != nil || len(res.Skipped) != 2 {
		t.Fatalf("got %+v, want nothing handed out", res)
	}
	for _, s := range res.Skipped {
		if s.Kind != SkipEditedAfterLabel || !strings.Contains(s.With, "can't read") {
			t.Fatalf("skip %+v", s)
		}
	}
	cl, err := r.Claim(context.Background(), "acme/app", "builder-2", "#51", []string{"b/x.go"})
	if err != nil {
		t.Fatal(err)
	}
	if cl.Status != Wait || cl.Lease != nil {
		t.Fatalf("claim with the texts unread: %+v", cl)
	}
	// A task the cached list doesn't hold is refused too.
	cl, err = r.Claim(context.Background(), "acme/app", "builder-3", "#77", []string{"c/x.go"})
	if err != nil {
		t.Fatal(err)
	}
	if cl.Status == Assigned {
		t.Fatalf("claim of an unlisted task with the texts unread: %+v", cl)
	}
}

// A task with no saved row (labelled before rows were kept) has its text
// saved as approved the first time it is seen and goes out; once that text
// changes with no delivery saying who changed it, it is held; a person's
// approval of the new text releases it. Edits approved as they are (a
// writer's) never hold it.
func TestEditedAfterLabelFirstSeenAndRelease(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	texts := &textsFake{}
	f := editedFake()
	f.issues = f.issues[:1]
	r := editedRouter(t, f, texts)
	res := next(t, r, "builder-1")
	if res.Task == nil || res.Task.Ref != "#50" {
		t.Fatalf("first seen: %+v", res)
	}
	if texts.rows["#50"].Approved != TextKey("Paths: a/**") || texts.seen != 1 {
		t.Fatalf("saved on first sight: %+v", texts.rows)
	}

	// The text changes; nothing says who changed it.
	f2 := editedFake()
	f2.issues = f2.issues[:1]
	f2.issues[0].Body = "Paths: a/**, .github/**"
	r2 := editedRouter(t, f2, texts)
	res = next(t, r2, "builder-2")
	if res.Task != nil {
		t.Fatalf("changed text handed out: %+v", res)
	}
	if s := skipOf(res, "#50"); s == nil || s.Kind != SkipEditedAfterLabel {
		t.Fatalf("changed text: %+v", res)
	}
	if !strings.Contains(res.Reason, "labelled again by a maintainer") {
		t.Fatalf("reason %q doesn't say what releases it", res.Reason)
	}

	// A maintainer labels it again (or edits it): approved as it reads.
	if err := texts.ApproveTaskText(ctx, "acme/app", "#50", TextKey(f2.issues[0].Body), "octo", now, now); err != nil {
		t.Fatal(err)
	}
	r3 := editedRouter(t, f2, texts)
	if res := next(t, r3, "builder-3"); res.Task == nil || res.Task.Ref != "#50" {
		t.Fatalf("after the approval: %+v", res)
	}
}

// A claim on a task the cached list doesn't hold is refused when its saved
// row says it is held, without another read of the git host.
func TestEditedAfterLabelClaimUnlisted(t *testing.T) {
	t.Parallel()
	texts := &textsFake{rows: map[string]TaskText{"#77": {Held: true, EditedBy: "mallory"}}}
	r := editedRouter(t, editedFake(), texts)
	cl, err := r.Claim(context.Background(), "acme/app", "builder-1", "#77", []string{"c/x.go"})
	if err != nil {
		t.Fatal(err)
	}
	if cl.Status != Wait || !strings.Contains(cl.Reason, "Edited by mallory") {
		t.Fatalf("claim %+v", cl)
	}
}

// A task whose source doesn't report its text (Mergepace's own list, a
// webhook task) counts as approved as it is, and with no store nothing is
// held.
func TestEditedAfterLabelOnlyReportedTexts(t *testing.T) {
	t.Parallel()
	texts := &textsFake{err: errors.New("never read")}
	r := &Router{TaskTexts: texts, Log: slog.New(slog.DiscardHandler)}
	tasks := []Task{{Ref: "M-1"}, {Ref: "#5", textKey: TextKey("x")}}
	got := r.markEdited(context.Background(), "acme/app", tasks)
	if got[0].edited != nil || got[1].edited == nil || tasks[1].edited != nil {
		t.Fatalf("marked %+v (the list given must stay as read)", got)
	}
	r.TaskTexts = nil
	if got := r.markEdited(context.Background(), "acme/app", tasks); got[1].edited != nil {
		t.Fatalf("no store held %+v", got)
	}
}

// The text key ignores how lines end, and changes with any edit.
func TestTextKey(t *testing.T) {
	t.Parallel()
	if TextKey("a\r\nPaths: x") != TextKey("a\nPaths: x") {
		t.Fatal("line ends changed the key")
	}
	if TextKey("Paths: x") == TextKey("Paths: x, y") {
		t.Fatal("an edit kept the key")
	}
}
