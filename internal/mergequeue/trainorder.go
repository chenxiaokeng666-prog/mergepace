package mergequeue

import (
	"cmp"
	"slices"
)

// HoldersFirst is an Order (#6442): a pull request that holds files others
// wait for goes first, the one that unblocks most before the one that
// unblocks fewer. Equal Waiting keeps OldestReady's order. It returns a new
// slice and never changes its argument.
func HoldersFirst(rs []Ready) []Ready {
	out := OldestReady(rs)
	slices.SortStableFunc(out, func(a, b Ready) int {
		return cmp.Compare(b.Waiting, a.Waiting)
	})
	return out
}
