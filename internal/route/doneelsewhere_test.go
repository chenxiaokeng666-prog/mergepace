package route

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/github"
)

// doneByMergeFake has one ready issue (#4324, the stand-in), and a pull
// request (#4341) that merged into main saying "Fixes #4324".
func doneByMergeFake() *fake {
	return &fake{
		issues: []github.Issue{{Number: 4324, Title: "Fix the thing", Body: "Paths: pkg/a.go"}},
		recent: []github.PullRequest{mergedBy(4341, "main", 4324)},
	}
}

// An open issue a merged pull request says it closes is not handed out
// (#4349), and the skip says which pull request did it.
func TestNextSkipsIssueClosedByMergedPull(t *testing.T) {
	t.Parallel()
	r := newRouter(t, doneByMergeFake())
	res, err := r.Next(context.Background(), "acme/app", "builder-1")
	if err != nil {
		t.Fatal(err)
	}
	if res.Status == Assigned {
		t.Fatalf("got %+v, want #4324 not handed out", res)
	}
	if len(res.Skipped) != 1 || res.Skipped[0].Task != "#4324" || res.Skipped[0].Kind != SkipDone ||
		!strings.Contains(res.Skipped[0].With, "#4341") || !strings.Contains(res.Skipped[0].With, "close the issue") {
		t.Fatalf("skipped %+v, want #4324 done by #4341, close the issue", res.Skipped)
	}
}

func TestClaimRefusesIssueClosedByMergedPull(t *testing.T) {
	t.Parallel()
	r := newRouter(t, doneByMergeFake())
	res, err := r.Claim(context.Background(), "acme/app", "builder-1", "#4324", []string{"pkg/a.go"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Wait || res.Lease != nil || len(res.Skipped) != 1 || !strings.Contains(res.Skipped[0].With, "#4341") {
		t.Fatalf("got %+v, want a wait naming #4341", res)
	}
}

// Merges into another branch, or without the issue, don't hide it.
func TestIssueStaysWhenMergeDoesNotClaimIt(t *testing.T) {
	t.Parallel()
	for name, recent := range map[string][]github.PullRequest{
		"another branch": {mergedBy(4341, "release", 4324)},
		"another issue":  {mergedBy(4341, "main", 4325)},
	} {
		f := doneByMergeFake()
		f.recent = recent
		res, err := newRouter(t, f).Next(context.Background(), "acme/app", "builder-1")
		if err != nil || res.Status != Assigned {
			t.Fatalf("%s: got %+v err %v, want assigned", name, res, err)
		}
	}
}

// An issue reopened after the merge is handed out again.
func TestReopenedIssueIsHandedOutAgain(t *testing.T) {
	t.Parallel()
	r := newRouter(t, doneByMergeFake())
	ctx := context.Background()
	if res, _ := r.Next(ctx, "acme/app", "builder-1"); res.Status == Assigned {
		t.Fatalf("before the reopen: got %+v", res)
	}
	r.RestoreTask("acme/app", 4324) // the "reopened" webhook
	res, err := r.Next(ctx, "acme/app", "builder-1")
	if err != nil || res.Status != Assigned || res.Task == nil || res.Task.Ref != "#4324" {
		t.Fatalf("after the reopen: got %+v err %v, want #4324 assigned", res, err)
	}
}

func TestDoneByMergeReopenOrder(t *testing.T) {
	t.Parallel()
	r := &Router{}
	at := now.Add(-time.Hour)
	merged := []mergedCloses{{pr: 1, closes: []int{5}, at: at.Add(-time.Hour)}, {pr: 2, closes: []int{5}, at: at}}
	if by := r.doneByMerge("a/b", 5, merged); by != 2 {
		t.Fatalf("by %d, want the newest merge, 2", by)
	}
	r.noteReopened("a/b", 5, at.Add(-30*time.Minute)) // between the two merges
	if by := r.doneByMerge("a/b", 5, merged); by != 2 {
		t.Fatalf("reopened before the newest merge: by %d, want 2", by)
	}
	r.noteReopened("a/b", 5, at.Add(time.Minute))
	if by := r.doneByMerge("a/b", 5, merged); by != 0 {
		t.Fatalf("reopened after the merge: by %d, want 0", by)
	}
	// A merge with no known time can't be compared: the issue stays out.
	if by := r.doneByMerge("a/b", 5, []mergedCloses{{pr: 3, closes: []int{5}}}); by != 3 {
		t.Fatalf("unknown merge time: by %d, want 3", by)
	}
	if by := r.doneByMerge("a/b", 0, merged); by != 0 {
		t.Fatalf("not a GitHub issue: by %d", by)
	}
}

func TestNoteReopenedIsBounded(t *testing.T) {
	t.Parallel()
	r := &Router{}
	for i := 1; i <= maxDropped+20; i++ {
		r.noteReopened("a/b", i, now.Add(time.Duration(i)*time.Second))
	}
	if n := len(r.reopened["a/b"]); n != maxDropped {
		t.Fatalf("%d kept, want %d", n, maxDropped)
	}
	r.noteReopened("a/b", 1, now.Add(48*time.Hour))
	if n := len(r.reopened["a/b"]); n != 1 {
		t.Fatalf("%d kept after a day, want 1", n)
	}
}

// The queue lists an open issue a merged pull request closes (#4359), so a
// person can be told to close it; it is gone once the issue is closed (no
// longer a ready task) or reopened after the merge.
func TestQueueListsIssueDoneElsewhere(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := doneByMergeFake()
	r := newRouter(t, f)
	q, err := r.Queue(ctx, "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if len(q.IssuesDoneElsewhere) != 1 || q.IssuesDoneElsewhere[0].Issue != 4324 || q.IssuesDoneElsewhere[0].By != 4341 || q.IssuesDoneElsewhere[0].Merged.IsZero() {
		t.Fatalf("listed %+v, want #4324 done by #4341", q.IssuesDoneElsewhere)
	}

	r.RestoreTask("acme/app", 4324) // reopened after the merge
	if q, _ = r.Queue(ctx, "acme/app"); len(q.IssuesDoneElsewhere) != 0 {
		t.Fatalf("after the reopen: listed %+v, want none", q.IssuesDoneElsewhere)
	}

	closed := doneByMergeFake()
	closed.issues = nil // the issue was closed
	if q, _ = newRouter(t, closed).Queue(ctx, "acme/app"); len(q.IssuesDoneElsewhere) != 0 {
		t.Fatalf("closed issue: listed %+v, want none", q.IssuesDoneElsewhere)
	}
}

func TestIssuesDoneElsewhereIsBoundedOldestFirst(t *testing.T) {
	t.Parallel()
	r := newRouter(t, &fake{})
	var tasks []Task
	var merged []mergedCloses
	for i := 1; i <= MaxDoneElsewhere+5; i++ {
		tasks = append(tasks, Task{Number: i})
		merged = append(merged, mergedCloses{pr: 1000 + i, closes: []int{i}, at: now.Add(-time.Duration(i) * time.Minute)})
	}
	got := r.issuesDoneElsewhere("a/b", tasks, merged)
	if len(got) != MaxDoneElsewhere || got[0].Issue != MaxDoneElsewhere+5 {
		t.Fatalf("got %d items, first %+v; want %d, oldest merge first", len(got), got[0], MaxDoneElsewhere)
	}
}
