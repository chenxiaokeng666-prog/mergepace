package route

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// fixMainAddRouter is baseFake with main red (open pull request #7 changes
// backend/api/users.go) and #50, the fixer's own pull request that fixes
// main, with refusals noted in notes and waits kept in w.
func fixMainAddRouter(t *testing.T, notes *startClaims, w *memWaits) *Router {
	t.Helper()
	f := baseFake()
	f.runs = redRuns()
	f.open = append(f.open, fixMainPull(50))
	f.files[50] = []string{"internal/store/dispatch_test.go"}
	r := newRouter(t, f)
	r.NoteStartClaim = notes.note
	r.PRWaits = w
	return r
}

// The 13 Dec case (#6492): main is red and the fix needs a file another
// open pull request holds (no live claim). add_files adds it to the
// fix-main claim and names that pull request, which will need main merged
// in; no wait is saved and no refusal noted.
func TestFixMainAddsFileAnOpenPullRequestHolds(t *testing.T) {
	t.Parallel()
	var notes startClaims
	w := &memWaits{}
	r := fixMainAddRouter(t, &notes, w)
	ctx := WithHolder(context.Background(), "acct:7")
	fix := must(r.Claim(ctx, "acme/app", "octo/fixer-s-0a0b0c0d", FixMainRef, nil))
	if fix.Status != Assigned || fix.Lease == nil {
		t.Fatalf("fix-main claim: %+v", fix)
	}
	notes.take()
	res, err := r.AddFiles(ctx, fix.Lease.ID, []string{"backend/api/users.go"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != FilesAdded || !slices.Equal(res.Added, []string{"backend/api/users.go"}) || len(res.Conflicts) != 0 || len(res.WaitsFor) != 0 {
		t.Fatalf("add_files: %+v, want the file added", res)
	}
	if !slices.Equal(res.SharedWith, []int{7}) || !strings.Contains(res.Reason, "Open pull request #7 changes them too") || !strings.Contains(res.Reason, "#7 will need main merged in") {
		t.Errorf("shared with %v, reason %q: want #7 named", res.SharedWith, res.Reason)
	}
	if !slices.Contains(res.Lease.Paths, "backend/api/users.go") {
		t.Errorf("claim paths %v, want the file", res.Lease.Paths)
	}
	if w.count() != 0 {
		t.Errorf("saved waits %+v, want none", w.rows)
	}
	if got := notes.take(); len(got) != 0 {
		t.Errorf("noted %+v, want nothing", got)
	}
}

// A file under a live claim is still refused to the fix-main task, as to
// any task, and the refusal is noted on the fixer's start (for the task
// and its own pull request's branch), so the dispatcher starts a fixer
// again once that claim ends. A file only an open pull request holds is
// still added in the same call.
func TestFixMainWaitsForALiveClaim(t *testing.T) {
	t.Parallel()
	var notes startClaims
	r := fixMainAddRouter(t, &notes, &memWaits{})
	ctx := WithHolder(context.Background(), "acct:7")
	other := must(r.Claim(ctx, "acme/app", "octo/b1", "#11", []string{"web/src/settings/a.ts"}))
	if other.Status != Assigned {
		t.Fatalf("claim #11: %+v", other)
	}
	fix := must(r.Claim(ctx, "acme/app", "octo/fixer-s-0a0b0c0d", FixMainRef, nil))
	if fix.Status != Assigned || fix.Lease == nil {
		t.Fatalf("fix-main claim: %+v", fix)
	}
	notes.take()
	res, err := r.AddFiles(ctx, fix.Lease.ID, []string{"web/src/settings/a.ts", "backend/api/users.go"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Conflict || !slices.Equal(res.Added, []string{"backend/api/users.go"}) || len(res.Conflicts) != 1 || res.Conflicts[0].With != "octo/b1 on #11" {
		t.Fatalf("add_files: %+v, want the claim's file refused and #7's added", res)
	}
	if slices.Contains(res.Lease.Paths, "web/src/settings/a.ts") {
		t.Errorf("claim paths %v: the claimed file was added", res.Lease.Paths)
	}
	if !strings.HasSuffix(res.Reason, fixMainWaitNote) || strings.Contains(res.Reason, "After:") {
		t.Errorf("reason %q, want it to end with the fix-main wait", res.Reason)
	}
	want := StartClaim{HeldClaim: "#11", File: "web/src/settings/a.ts"}
	got := notes.take()
	var tasks []string
	for _, n := range got {
		if n.repo != "acme/app" || n.id != "s-0a0b0c0d" || n.holder != "acct:7" || n.c != want {
			t.Errorf("noted %+v, want %+v on start s-0a0b0c0d", n, want)
		}
		tasks = append(tasks, n.task)
	}
	if !slices.Equal(tasks, []string{FixMainRef, "claude/fix-tests"}) {
		t.Errorf("noted for %v, want the task and its pull request's branch", tasks)
	}
}

// No other task gets the exception: a file an open pull request holds is
// refused to a claim on any other task, which waits for that pull request
// as before, and nothing is noted on its start.
func TestOnlyFixMainSkipsOpenPullRequests(t *testing.T) {
	t.Parallel()
	var notes startClaims
	w := &memWaits{}
	r := fixMainAddRouter(t, &notes, w)
	ctx := WithHolder(context.Background(), "acct:7")
	mine := must(r.Claim(ctx, "acme/app", "octo/b2-s-0e0f0a0b", "#11", []string{"web/src/settings/a.ts"}))
	if mine.Status != Assigned {
		t.Fatalf("claim #11: %+v", mine)
	}
	notes.take()
	res, err := r.AddFiles(ctx, mine.Lease.ID, []string{"backend/api/users.go"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Conflict || len(res.Added) != 0 || len(res.SharedWith) != 0 || !slices.Equal(res.WaitsFor, []int{7}) {
		t.Fatalf("add_files: %+v, want the file refused and a wait for #7", res)
	}
	if got := notes.take(); len(got) != 0 {
		t.Errorf("noted %+v, want nothing", got)
	}
}
