package mergequeue

import (
	"slices"
	"testing"
	"time"
)

func orderNumbers(rs []Ready) []int {
	var n []int
	for _, r := range rs {
		n = append(n, r.Number)
	}
	return n
}

func TestHoldersFirst(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	in := []Ready{
		{Number: 1, Since: base},
		{Number: 2, Since: base.Add(time.Minute)},
		{Number: 3, Since: base.Add(2 * time.Minute), Waiting: 6},
		{Number: 4, Since: base.Add(3 * time.Minute), Waiting: 2},
		{Number: 5, Since: base.Add(4 * time.Minute), Waiting: 2},
	}
	orig := slices.Clone(in)
	got := orderNumbers(HoldersFirst(in))
	if want := []int{3, 4, 5, 1, 2}; !slices.Equal(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
	if !slices.EqualFunc(in, orig, func(a, b Ready) bool { return a.Number == b.Number && a.Waiting == b.Waiting }) {
		t.Fatalf("argument changed: %v", orderNumbers(in))
	}
}

func TestHoldersFirstEqualKeepsOldest(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	in := []Ready{{Number: 9, Since: base.Add(time.Hour)}, {Number: 8, Since: base}, {Number: 7, Since: base}}
	if got, want := orderNumbers(HoldersFirst(in)), orderNumbers(OldestReady(in)); !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
