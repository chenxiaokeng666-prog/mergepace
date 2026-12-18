package route

import (
	"testing"
)

// A claim given back by a run whose agent ended at once (NoteFastEnd, from
// release with ended_fast) isn't a strike (#6509); the mark covers one
// give-back only, and a plain give-back still counts.
func TestGiveBackOfAFastEndNotCounted(t *testing.T) {
	t.Parallel()
	clock := now
	f := baseFake()
	g := &giveBacksFake{}
	r := waitRouter(t, f, &memWaits{}, &clock)
	r.GiveBacks = g
	r.Leases.GaveBack = r.NoteGiveBack

	res := next(t, r, "octo/b1")
	if res.Lease == nil {
		t.Fatalf("no task: %+v", res)
	}
	ref := res.Task.Ref
	r.NoteFastEnd("acme/app", ref)
	if err := r.Leases.Release(res.Lease.ID); err != nil {
		t.Fatal(err)
	}
	if n := g.count(ref); n != 0 {
		t.Fatalf("%d give-backs saved for a run that ended at once, want 0", n)
	}

	// The mark was used up: the next give-back of the task counts.
	clock = clock.Add(10 * 60e9)
	r.Invalidate("acme/app")
	again, err := r.Claim(t.Context(), "acme/app", "octo/b2", ref, res.Task.Paths)
	if err != nil || again.Lease == nil {
		t.Fatalf("claim again: %+v %v", again, err)
	}
	if err := r.Leases.Release(again.Lease.ID); err != nil {
		t.Fatal(err)
	}
	if n := g.count(ref); n != 1 {
		t.Fatalf("plain give-back: %d saved, want 1", n)
	}
}
