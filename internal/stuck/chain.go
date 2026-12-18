package stuck

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// chainKinds are the item kinds a stuck pull request in a stack shows
// itself, so the ones behind it fold into the one that unblocks them.
var chainKinds = map[string]bool{
	AbandonedDraft: true, FailingNotFixed: true, ChangesNotFixed: true,
	ApprovedNotMerged: true, CIStopped: true, ReviewWaiting: true,
	ReviewNotStarted: true, ReviewNotCounted: true,
}

// groupChains shows a stuck chain of stacked pull requests once. A pull
// request in the chain with a stuck item whose own WaitsFor holds no pull
// request with a stuck item is the head: the pull requests that wait for it
// (directly or through others) and are stuck too lose their items, and the
// head's says how many wait behind it. Built from the facts only: nothing is
// read from the code host.
func groupChains(out []Item, prs []PR) []Item {
	waits := map[int][]int{}
	for _, p := range prs {
		if len(p.WaitsFor) > 0 {
			waits[p.Number] = p.WaitsFor
		}
	}
	if len(waits) == 0 {
		return out
	}
	stuckAt := map[int]int{} // pull request number to its index in out
	for i, it := range out {
		var n int
		if chainKinds[it.Kind] {
			if _, err := fmt.Sscanf(it.Ref, "PR #%d", &n); err == nil {
				if _, seen := stuckAt[n]; !seen {
					stuckAt[n] = i
				}
			}
		}
	}
	// root finds the head a stuck pull request stacks behind: the farthest
	// stuck one up the chain (visited guards a loop).
	root := func(n int) int {
		seen := map[int]bool{n: true}
		for {
			next := 0
			for _, w := range waits[n] {
				if _, ok := stuckAt[w]; ok && !seen[w] {
					next = w
					break
				}
			}
			if next == 0 {
				return n
			}
			seen[next] = true
			n = next
		}
	}
	behind := map[int][]int{}
	for n := range stuckAt {
		if r := root(n); r != n && root(r) == r {
			behind[r] = append(behind[r], n)
		}
	}
	drop := map[int]bool{}
	for r, ns := range behind {
		slices.Sort(ns)
		refs := make([]string, len(ns))
		for i, n := range ns {
			refs[i] = "#" + strconv.Itoa(n)
			drop[stuckAt[n]] = true
		}
		it := &out[stuckAt[r]]
		more := "Unblocks 1 more: " + refs[0] + "."
		if len(ns) > 1 {
			more = fmt.Sprintf("Unblocks %d more: %s.", len(ns), strings.Join(refs, ", "))
		}
		it.Why += " " + more
	}
	if len(drop) == 0 {
		return out
	}
	kept := make([]Item, 0, len(out)-len(drop))
	for i, it := range out {
		if !drop[i] {
			kept = append(kept, it)
		}
	}
	return kept
}
