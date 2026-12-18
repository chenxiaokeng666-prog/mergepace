package web

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// With Server.autoReverted full of one organization's commits, another
// organization's commit taken a moment ago is still known as taken.
func TestAutoRevertedEvictsInsteadOfEmptying(t *testing.T) {
	t.Parallel()
	s := &Server{Now: time.Now}
	ctx := context.Background()
	if first, err := s.takeAutoRevert(ctx, "acme/app", "gh:1", "abc", 7); err != nil || !first {
		t.Fatalf("first take = %v, %v", first, err)
	}
	for i := 0; i < autoRevertedMax+10; i++ {
		if _, err := s.takeAutoRevert(ctx, "other/x", "gh:2", fmt.Sprintf("c%d", i), i); err != nil {
			t.Fatal(err)
		}
	}
	if first, _ := s.takeAutoRevert(ctx, "acme/app", "gh:1", "abc", 7); first {
		t.Fatal("another organization's busy commits made Mergepace forget a taken revert")
	}
	s.mu.Lock()
	n := s.autoRevertMemory().Len()
	s.mu.Unlock()
	if n != autoRevertedMax {
		t.Fatalf("%d kept, want %d", n, autoRevertedMax)
	}
}
