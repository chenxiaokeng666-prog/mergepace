package route

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mergepace/mergepace/internal/lease"
)

// The label check reads the git host outside the repository's lock: while
// it waits on a slow host, an agent that holds a task still gets its
// renewal at once.
func TestLabelCheckDoesNotHoldTheLock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := baseFake()
		f.open = nil
		r := newRouter(t, f)
		ctx := context.Background()
		first, err := r.Next(ctx, "acme/app", "builder-1") // reads the list fresh: no check
		if err != nil || first.Task == nil || first.Task.Ref != "#10" {
			t.Fatalf("first ask: %+v %v", first, err)
		}
		slow := &blockingIssues{fake: f, entered: make(chan struct{}, 1), release: make(chan struct{})}
		r.Src = slow
		done := make(chan Result, 1)
		go func() {
			res, err := r.Next(ctx, "acme/app", "builder-2") // cached list: checks the label
			if err != nil {
				t.Error(err)
			}
			done <- res
		}()
		select {
		case <-slow.entered:
		case <-time.After(5 * time.Second):
			t.Fatal("builder-2 never checked the label")
		}
		renewed := make(chan Result, 1)
		go func() {
			res, _ := r.Next(ctx, "acme/app", "builder-1")
			renewed <- res
		}()
		select {
		case res := <-renewed:
			if res.Lease == nil || res.Lease.ID != first.Lease.ID {
				t.Fatalf("renewal: %+v", res)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("renewal waited for the slow label check")
		}
		close(slow.release)
		res := <-done
		if res.Task == nil || res.Task.Ref != "#11" {
			t.Fatalf("builder-2 got %s %+v, want #11", res.Status, res.Task)
		}
	})
}

// Two server copies on one set of claims: the pace target is counted inside
// the grant, so a copy that read the claims before the other granted still
// stops at the target.
func TestGrantCheckedStopsAtPaceTargetUnderRace(t *testing.T) {
	r := newRouter(t, baseFake())
	r.Config.Pace.MinAgents = 1
	r.Config.Pace.MaxAgents = 1
	const repo = "acme/app"
	snap := &snapshot{}
	lim, _ := r.limits(repo)
	gate := func(a []lease.Lease) (Result, bool) { return r.startCheck("acme/app", snap, a, lim, 0) }
	ttl := r.mustTTL(repo)
	// Both copies saw no claims and passed the early pace check.
	if _, err := r.Leases.GrantChecked(repo, "builder-a", "token:A", "#1", []string{"a/**"}, ttl, now, claimCheck(Task{Ref: "#1", Paths: []string{"a/**"}}, "builder-a", "token:A", gate)); err != nil {
		t.Fatal(err)
	}
	_, err := r.Leases.GrantChecked(repo, "builder-b", "token:B", "#2", []string{"b/**"}, ttl, now, claimCheck(Task{Ref: "#2", Paths: []string{"b/**"}}, "builder-b", "token:B", gate))
	c, ok := asClash(err)
	if !ok || c.wait == nil || c.wait.Why != PaceReached {
		t.Fatalf("second grant: %v, want a refusal for the pace target", err)
	}
	if got := len(r.Leases.Active(repo, now)); got != 1 {
		t.Fatalf("%d claims active, want 1", got)
	}
}
