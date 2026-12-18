package route

import (
	"context"
	"testing"
	"time"
)

// A claim given back because add_files found a file held by an open pull
// request (the task now waits for it) isn't a strike (#6496): given back
// twice it still isn't set aside. A plain give-back still counts.
func TestGiveBackForPRWaitNotCounted(t *testing.T) {
	t.Parallel()
	ctx := WithHolder(context.Background(), "account:1")
	clock := now
	f := baseFake()
	w := &memWaits{}
	g := &giveBacksFake{}
	r := waitRouter(t, f, w, &clock)
	r.GiveBacks = g
	r.Leases.GaveBack = r.NoteGiveBack
	// Fill the cached read the give-back uses.
	if warm := next(t, r, "octo/warm"); warm.Lease != nil {
		if err := r.Leases.Release(warm.Lease.ID); err != nil {
			t.Fatal(err)
		}
		g.saved = nil
		clock = clock.Add(10 * time.Minute)
		r.Invalidate("acme/app")
	}

	for i := 0; i < 1; i++ {
		mine, err := r.Claim(ctx, "acme/app", "octo/b1", "#11", []string{"web/src/settings/a.ts"})
		if err != nil || mine.Status != Assigned {
			t.Fatalf("claim %d: %+v %v", i, mine, err)
		}
		res, err := r.AddFiles(ctx, mine.Lease.ID, []string{"backend/api/users.go"})
		if err != nil || res.Status != Conflict {
			t.Fatalf("add_files %d: %+v %v", i, res, err)
		}
		if err := r.Leases.Release(mine.Lease.ID); err != nil {
			t.Fatal(err)
		}
		clock = clock.Add(10 * time.Minute)
		r.Invalidate("acme/app")
	}
	if n := g.count("#11"); n != 0 {
		t.Fatalf("%d give-backs saved for a task waiting for a pull request, want 0", n)
	}

	// A plain give-back of another task still counts.
	res := next(t, r, "octo/b2")
	if res.Lease == nil {
		t.Fatalf("no task: %+v", res)
	}
	if err := r.Leases.Release(res.Lease.ID); err != nil {
		t.Fatal(err)
	}
	if n := g.count(res.Task.Ref); n != 1 {
		t.Fatalf("plain give-back of %s: %d saved, want 1", res.Task.Ref, n)
	}
}
