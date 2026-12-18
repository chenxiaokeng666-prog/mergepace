package route

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/github"
)

// heldFake is two free tasks, #11 then #12, touching different files.
func heldFake() *fake {
	f := baseFake()
	f.issues = f.issues[1:] // #11 and #12; #10 clashes with PR #7
	return f
}

// setIssue changes issue n on the fake git host.
func setIssue(f *fake, n int, change func(*github.Issue)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.issues {
		if f.issues[i].Number == n {
			change(&f.issues[i])
		}
	}
}

// An issue assigned to anyone counts as taken: next_task skips it,
// claim_task answers who has it, the board lists it, and once the
// assignee is removed (the webhook's change) it is handed out again.
func TestHeldByAssignee(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := heldFake()
	setIssue(f, 11, func(is *github.Issue) { is.Assignees = []github.Assignee{{Login: "copilot"}} })
	r := newRouter(t, f)

	res, err := r.Next(ctx, "acme/app", "builder-1")
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Assigned || res.Task.Ref != "#12" {
		t.Fatalf("got %s %+v, want #12 (#11 is assigned)", res.Status, res.Task)
	}
	if again, _ := r.Next(ctx, "acme/app", "builder-2"); again.Status == Assigned {
		t.Fatalf("second agent got %+v, want nothing: #11 is assigned", again.Task)
	}
	st, err := r.Status(ctx, "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if want := []TakenTask{{Task: "#11", Title: "New settings screen", HeldBy: "copilot"}}; !reflect.DeepEqual(st.Taken, want) {
		t.Fatalf("taken = %+v, want %+v", st.Taken, want)
	}
	q, err := r.Queue(ctx, "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if q.Ready != 0 {
		t.Fatalf("queue ready = %d, want 0 (#11 is assigned, #12 claimed)", q.Ready)
	}

	c, err := r.Claim(ctx, "acme/app", "builder-3", "#11", []string{"web/src/settings/**"})
	if err != nil {
		t.Fatal(err)
	}
	if c.Status != Conflict || c.Lease != nil || !strings.Contains(c.Reason, "held by copilot") ||
		len(c.Skipped) != 1 || c.Skipped[0].With != "held by copilot" {
		t.Fatalf("claim on an assigned issue: %+v", c)
	}

	// Unassigned: the issues webhook changes the task list.
	setIssue(f, 11, func(is *github.Issue) { is.Assignees = nil })
	r.Changed("acme/app", Change{Tasks: true, Issue: 11})
	res, err = r.Next(ctx, "acme/app", "builder-3")
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Assigned || res.Task.Ref != "#11" {
		t.Fatalf("after unassigning: got %s %+v, want #11", res.Status, res.Task)
	}
	if st, _ := r.Status(ctx, "acme/app"); len(st.Taken) != 0 {
		t.Fatalf("taken after unassigning = %+v, want none", st.Taken)
	}
}

// With agents.labels set, an issue carrying one of them (in any letter
// case) counts as taken; other labels don't. Removing the label frees it.
func TestHeldByLabel(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := heldFake()
	setIssue(f, 11, func(is *github.Issue) { is.Labels = []github.Label{{Name: "agent-ready"}, {Name: "Jules"}} })
	setIssue(f, 12, func(is *github.Issue) { is.Labels = []github.Label{{Name: "agent-ready"}, {Name: "bug"}} })
	r := newRouter(t, f)
	r.Config.Agents.Labels = []string{"jules"}

	res, err := r.Next(ctx, "acme/app", "builder-1")
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Assigned || res.Task.Ref != "#12" {
		t.Fatalf("got %s %+v, want #12 (#11 carries the jules label; bug is any label)", res.Status, res.Task)
	}
	st, _ := r.Status(ctx, "acme/app")
	if want := []TakenTask{{Task: "#11", Title: "New settings screen", HeldBy: "Jules", Label: true}}; !reflect.DeepEqual(st.Taken, want) {
		t.Fatalf("taken = %+v, want %+v", st.Taken, want)
	}
	c, _ := r.Claim(ctx, "acme/app", "builder-2", "#11", []string{"web/src/settings/**"})
	if c.Status != Conflict || c.Lease != nil || !strings.Contains(c.Reason, `held by the "Jules" label`) {
		t.Fatalf("claim on a labelled issue: %+v", c)
	}

	setIssue(f, 11, func(is *github.Issue) { is.Labels = []github.Label{{Name: "agent-ready"}} })
	r.Changed("acme/app", Change{Tasks: true, Issue: 11})
	if res, _ := r.Next(ctx, "acme/app", "builder-2"); res.Status != Assigned || res.Task.Ref != "#11" {
		t.Fatalf("after unlabelling: got %s %+v, want #11", res.Status, res.Task)
	}
}

// With agents.labels empty (the default), only assignees count: a label
// of any name leaves the task free.
func TestHeldLabelsEmpty(t *testing.T) {
	t.Parallel()
	f := heldFake()
	setIssue(f, 11, func(is *github.Issue) { is.Labels = []github.Label{{Name: "jules"}} })
	r := newRouter(t, f)
	res, err := r.Next(context.Background(), "acme/app", "builder-1")
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Assigned || res.Task.Ref != "#11" {
		t.Fatalf("got %s %+v, want #11", res.Status, res.Task)
	}
	if st, _ := r.Status(context.Background(), "acme/app"); len(st.Taken) != 0 {
		t.Fatalf("taken = %+v, want none", st.Taken)
	}
}

// An issue assigned after the list was read (no webhook yet) is caught by
// the check right before it goes out; once it is unassigned again, the
// webhook (RestoreTask, then the change) lets it go out at once.
func TestHeldCheckedBeforeHandOut(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := heldFake()
	r, c := checkingRouter(t, f)
	if _, err := r.Queue(ctx, "acme/app"); err != nil { // the list is read and cached: #11 free
		t.Fatal(err)
	}
	setIssue(f, 11, func(is *github.Issue) { is.Assignees = []github.Assignee{{Login: "octo"}} })
	res, err := r.Next(ctx, "acme/app", "builder-1")
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Assigned || res.Task.Ref != "#12" {
		t.Fatalf("got %s %+v, want #12 (#11 was assigned since the list was read)", res.Status, res.Task)
	}
	if got := c.checked(); len(got) == 0 || got[0] != 11 {
		t.Fatalf("checked %v, want #11 checked first", got)
	}

	setIssue(f, 11, func(is *github.Issue) { is.Assignees = nil })
	r.RestoreTask("acme/app", 11)
	r.Changed("acme/app", Change{Tasks: true, Issue: 11})
	if res, _ := r.Next(ctx, "acme/app", "builder-2"); res.Status != Assigned || res.Task.Ref != "#11" {
		t.Fatalf("after unassigning: got %s %+v, want #11", res.Status, res.Task)
	}
}

// The caller's own open pull request for an assigned issue is a fix round:
// the claim isn't held back by the assignee.
func TestHeldOwnPullClaims(t *testing.T) {
	t.Parallel()
	f := heldFake()
	setIssue(f, 11, func(is *github.Issue) { is.Assignees = []github.Assignee{{Login: "someone"}} })
	f.open = append(f.open, samePull(40, "claude/11-settings", "claude[bot]", 11))
	f.files[40] = []string{"web/src/settings/a.ts"}
	r := newRouter(t, f)
	res, err := r.Claim(context.Background(), "acme/app", "builder-1", "#11", []string{"web/src/settings/**"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Assigned {
		t.Fatalf("fix round on an assigned issue: %s %s", res.Status, res.Reason)
	}
}

// When the tasks can't be read, a claim on a task can't be checked for an
// assignee: it waits (fail closed).
func TestHeldUnreadWaits(t *testing.T) {
	t.Parallel()
	f := heldFake()
	f.issuesErr = errors.New("host down")
	r := newRouter(t, f)
	res, err := r.Claim(context.Background(), "acme/app", "builder-1", "#11", []string{"web/src/settings/**"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Wait || res.Lease != nil || !strings.Contains(res.Reason, "Couldn't read the tasks") {
		t.Fatalf("claim with the tasks unread: %+v", res)
	}
}

// A label launcher's label counts as taken like an agents.labels one, with
// no agents.labels set, and the settings' own labels stay.
func TestHeldByLauncherLabel(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := heldFake()
	setIssue(f, 11, func(is *github.Issue) { is.Labels = []github.Label{{Name: "agent-ready"}, {Name: "Jules"}} })
	r := newRouter(t, f)
	r.Config.Agents.Labels = []string{"other"}
	r.LauncherLabels = func(repo string) []string {
		if repo != "acme/app" {
			return []string{"nothing-here"}
		}
		return []string{"jules", "OTHER"}
	}
	got, err := r.ConfigOf("acme/app")
	if err != nil || !reflect.DeepEqual(got.Agents.Labels, []string{"other", "jules"}) {
		t.Fatalf("labels = %v, %v; want [other jules]", got.Agents.Labels, err)
	}
	if !reflect.DeepEqual(r.Config.Agents.Labels, []string{"other"}) {
		t.Fatalf("the server's own labels changed: %v", r.Config.Agents.Labels)
	}
	res, err := r.Next(ctx, "acme/app", "builder-1")
	if err != nil {
		t.Fatal(err)
	}
	if res.Status == Assigned && res.Task.Ref == "#11" {
		t.Fatalf("handed out #11, which carries the launcher's jules label")
	}
	if st, _ := r.Status(ctx, "acme/app"); len(st.Taken) != 1 || st.Taken[0].Task != "#11" || !st.Taken[0].Label {
		t.Fatalf("taken = %+v, want #11 held by the label", st.Taken)
	}
}
