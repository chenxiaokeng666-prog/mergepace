package dispatch

// Fair share of dispatcher time per organization (#722; design
// docs/design/launch/README.md, "From 1 agent to 1,000 or more", part 7):
// Loop runs at most MaxRuns repositories at once, and when more wait for a
// run, the next free slot goes to the organization with the fewest runs
// going, taking turns between organizations that tie. So an organization
// with a thousand repositories due in the same second can't make a small
// organization's repository wait behind all of them: it waits at most for
// one run to end.

import (
	"context"
	"strings"
	"sync"
)

// orgOf is the lower-case organization (owner) of repo, the part before
// its "/"; a name without one is its own organization.
func orgOf(repo string) string {
	org, _, _ := strings.Cut(strings.ToLower(repo), "/")
	return org
}

// fairSlots hands out a fixed number of run slots, fairly between
// organizations. Its memory is one entry per run waiting for a slot (each
// already a repository Loop scheduled) and per organization with runs
// going or waiting.
type fairSlots struct {
	mu   sync.Mutex
	free int
	// queued: organization → the runs waiting for a slot, first come
	// first served within the organization.
	queued map[string][]chan struct{}
	// turns: the organizations with runs waiting, in the order they get
	// a slot when they tie on runs going; one served goes to the back.
	turns []string
	// going: organization → its runs holding a slot.
	going map[string]int
}

func newFairSlots(n int) *fairSlots {
	return &fairSlots{free: n, queued: map[string][]chan struct{}{}, going: map[string]int{}}
}

// acquire takes a slot for a run of org's repository, waiting for one
// while none is free or others wait. It returns false, holding no slot,
// when ctx ends first.
func (f *fairSlots) acquire(ctx context.Context, org string) bool {
	f.mu.Lock()
	if f.free > 0 && len(f.turns) == 0 {
		f.free--
		f.going[org]++
		f.mu.Unlock()
		return true
	}
	ch := make(chan struct{})
	if len(f.queued[org]) == 0 {
		f.turns = append(f.turns, org)
	}
	f.queued[org] = append(f.queued[org], ch)
	f.mu.Unlock()
	select {
	case <-ch:
		return true
	case <-ctx.Done():
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	q := f.queued[org]
	for i, c := range q {
		if c == ch { // still waiting: leave the queue
			f.queued[org] = append(q[:i:i], q[i+1:]...)
			if len(f.queued[org]) == 0 {
				f.dropTurn(org)
			}
			return false
		}
	}
	// Given a slot just as ctx ended: hand it on.
	f.releaseLocked(org)
	return false
}

// release gives back a slot a run of org's repository held.
func (f *fairSlots) release(org string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.releaseLocked(org)
}

func (f *fairSlots) releaseLocked(org string) {
	if f.going[org]--; f.going[org] <= 0 {
		delete(f.going, org)
	}
	if len(f.turns) == 0 {
		f.free++
		return
	}
	// The organization with the fewest runs going; the first in turns
	// among those that tie.
	pick := 0
	for i, o := range f.turns {
		if f.going[o] < f.going[f.turns[pick]] {
			pick = i
		}
	}
	next := f.turns[pick]
	q := f.queued[next]
	ch := q[0]
	q[0] = nil
	f.queued[next] = q[1:]
	f.turns = append(f.turns[:pick], f.turns[pick+1:]...)
	if len(f.queued[next]) == 0 {
		delete(f.queued, next)
	} else {
		f.turns = append(f.turns, next) // its next run waits for its turn
	}
	f.going[next]++
	close(ch)
}

// dropTurn removes org from turns (f.mu held) once it has no run waiting.
func (f *fairSlots) dropTurn(org string) {
	delete(f.queued, org)
	for i, o := range f.turns {
		if o == org {
			f.turns = append(f.turns[:i], f.turns[i+1:]...)
			return
		}
	}
}
