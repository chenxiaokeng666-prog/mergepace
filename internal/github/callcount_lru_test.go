package github

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// With the past answers full, the installation asked about most recently
// keeps its answer after one more is added; the oldest goes instead.
func TestPastAnswersEvictOldestFirst(t *testing.T) {
	t.Parallel()
	clk := &safeClock{t: time.Date(2026, 11, 20, 9, 30, 0, 0, time.UTC)}
	srv := countServer(t, time.Date(2026, 11, 20, 23, 0, 0, 0, time.UTC), func() int { return 4000 })
	c := countClient(srv, clk, quiet)
	k := c.KeepCalls(&memCalls{}, "")
	ctx := context.Background()
	if _, err := c.PastHours(ctx, "acme", "app", 1); err != nil {
		t.Fatal(err)
	}
	inst := displayKey(func() string { key, _ := c.keyFor(repoPath("acme", "app")); return key }())
	for i := range pastKept - 1 {
		k.past.Put(fmt.Sprintf("other%d", i), pastRead{})
	}
	// The one asked about last: acme's answer is the most recent now.
	if _, err := c.PastHours(ctx, "acme", "app", 1); err != nil {
		t.Fatal(err)
	}
	k.past.Put("one-more", pastRead{})
	if _, ok := k.past.Get(inst); !ok {
		t.Fatal("the installation asked about most recently lost its answer")
	}
	if _, ok := k.past.Get("other0"); ok {
		t.Fatal("the oldest answer was kept; want it evicted")
	}
	if n := k.past.Len(); n > pastKept {
		t.Fatalf("holds %d answers, want at most %d", n, pastKept)
	}
}
